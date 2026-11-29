package partnerintake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	types "github.com/oapi-codegen/runtime/types"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	gethandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/case/get"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
)

var (
	ErrNotFound = errors.New("папка или позиция не найдена")
	ErrConflict = errors.New("сведения расходятся с ранее подтверждённой версией")
	ErrInvalid  = errors.New("некорректные сведения партнёрского дела")
)

const (
	IncomingTopic = "partner.intake.client"
	RequestTopic  = "partner.intake.bank"
)

type Repository struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) Handle(ctx context.Context, e *partnerpb.PartnerEvent) error {
	app, err := uuid.Parse(e.GetAggregateId())
	if err != nil || app == uuid.Nil {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		switch body := e.GetPayload().(type) {
		case *partnerpb.PartnerEvent_IntakeSubmitted:
			return receiveIntake(ctx, tx, app, body.IntakeSubmitted, e.CorrelationId)
		case *partnerpb.PartnerEvent_CollectionRouted:
			if body.CollectionRouted.GetApplicationId() != app.String() {
				return ErrInvalid
			}
			return applyRouting(ctx, tx, app, body.CollectionRouted)
		case *partnerpb.PartnerEvent_CollectionAnswered:
			if body.CollectionAnswered.GetApplicationId() != app.String() {
				return ErrInvalid
			}
			return updateTask(ctx, tx, app, body.CollectionAnswered.RequirementId, body.CollectionAnswered.RequestRevision, func(task *partner.BankCollectionTask) error { return answered(task, body.CollectionAnswered) })
		default:
			return ErrInvalid
		}
	})
}

func receiveIntake(ctx context.Context, tx pgx.Tx, app uuid.UUID, p *partnerpb.PartnerIntakeSubmitted, correlation string) error {
	if p.GetDossierVersion() < 1 || p.GetProductVersion() < 1 {
		return ErrInvalid
	}
	product, err := uuid.Parse(p.GetProductId())
	if err != nil || product == uuid.Nil {
		return ErrInvalid
	}
	org, err := uuid.Parse(p.GetOrgId())
	if err != nil || org == uuid.Nil {
		return ErrInvalid
	}
	if p.GetAttribution() == nil {
		return ErrInvalid
	}
	if err = settlement.CaptureIntake(ctx, tx, app, org, p.Attribution, p.GetCompany().GetInn()); err != nil {
		return err
	}
	view := partner.BankCollection{ApplicationId: app, DossierVersion: p.DossierVersion, RequestFromClient: []partner.CollectionItemSpec{}, SuppliedDocuments: []common.DocumentMetadata{}, Tasks: []partner.BankCollectionTask{}, SuppliedFields: gethandler.IntakeFields(p.SuppliedForm, p.Company)}
	for _, d := range p.SuppliedDocuments {
		doc, err := document(d)
		if err != nil {
			return err
		}
		view.SuppliedDocuments = append(view.SuppliedDocuments, *doc)
	}
	view.RequestFromClient, err = selectors(p.RequestFromClient)
	if err != nil {
		return err
	}
	options, err := selectors(p.CollectionOptions)
	if err != nil {
		return err
	}
	if len(options) == 0 {
		// Older producers transmitted just the selected items. Their cutoff month is unknown.
		options = slices.Clone(view.RequestFromClient)
	}
	view.CollectionOptions = &options
	for _, item := range view.RequestFromClient {
		if !allows(options, item) {
			return ErrInvalid
		}
		view.Tasks = append(view.Tasks, partner.BankCollectionTask{Item: item, Status: partner.BankCollectionTaskStatusOPEN, RequestRevision: 1})
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(p)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	tag, err := tx.Exec(ctx, `INSERT INTO partner_intakes(application_id,product_id,product_version,dossier_version,snapshot_hash,collection) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(application_id) DO NOTHING`, app, product, p.ProductVersion, p.DossierVersion, hash[:], view)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var saved []byte
		if err = tx.QueryRow(ctx, "SELECT snapshot_hash FROM partner_intakes WHERE application_id=$1", app).Scan(&saved); err != nil {
			return err
		}
		if !bytes.Equal(saved, hash[:]) {
			return ErrConflict
		}
		return nil
	}
	for _, task := range view.Tasks {
		if err = sendRequest(ctx, tx, app, task, correlation); err != nil {
			return err
		}
	}
	return nil
}

func selectors(src []*partnerpb.CollectionSelector) ([]partner.CollectionItemSpec, error) {
	items := make([]partner.CollectionItemSpec, 0, len(src))
	seen := make(map[string]bool, len(src))
	for _, s := range src {
		item, err := partnercheck.FromProto(s)
		if err != nil || seen[item.RequirementId] {
			return nil, ErrInvalid
		}
		items = append(items, item)
		seen[item.RequirementId] = true
	}
	return items, nil
}

func allows(options []partner.CollectionItemSpec, item partner.CollectionItemSpec) bool {
	// Both values pass canonical validation; the key encodes the discriminator and period.
	return slices.ContainsFunc(options, func(option partner.CollectionItemSpec) bool { return option.RequirementId == item.RequirementId })
}

func sendRequest(ctx context.Context, tx pgx.Tx, app uuid.UUID, t partner.BankCollectionTask, correlation string) error {
	s, err := partnercheck.ToProto(t.Item)
	if err != nil {
		return err
	}
	return partnerstream.Enqueue(ctx, tx, RequestTopic, &partnerpb.PartnerEvent{AggregateId: app.String(), CorrelationId: correlation, Payload: &partnerpb.PartnerEvent_CollectionRequested{CollectionRequested: &partnerpb.CollectionRequested{ApplicationId: app.String(), Item: s, RequestRevision: t.RequestRevision}}})
}

func load(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, app uuid.UUID, lock bool,
) (partner.BankCollection, error) {
	var view partner.BankCollection
	query := "SELECT collection FROM partner_intakes WHERE application_id=$1"
	if lock {
		query += " FOR UPDATE"
	}
	err := q.QueryRow(ctx, query, app).Scan(&view)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	if err == nil && view.CollectionOptions == nil {
		// Pre-upgrade stored intakes retain correction rights for items the bank actually saw.
		options := append([]partner.CollectionItemSpec{}, view.RequestFromClient...)
		for _, t := range view.Tasks {
			if partnercheck.Validate(t.Item) == nil && !allows(options, t.Item) {
				options = append(options, t.Item)
			}
		}
		view.CollectionOptions = &options
	}
	return view, err
}

func updateTask(ctx context.Context, tx pgx.Tx, app uuid.UUID, key string, rev int64, fn func(*partner.BankCollectionTask) error) error {
	view, err := load(ctx, tx, app, true)
	if err != nil {
		return err
	}
	for i := range view.Tasks {
		t := &view.Tasks[i]
		if t.Item.RequirementId != key {
			continue
		}
		if rev <= 0 || rev > t.RequestRevision {
			return ErrInvalid
		}
		if rev < t.RequestRevision {
			return nil
		}
		if err := fn(t); err != nil {
			return err
		}
		return save(ctx, tx, view)
	}
	return ErrNotFound
}

func save(ctx context.Context, tx pgx.Tx, view partner.BankCollection) error {
	_, err := tx.Exec(ctx, "UPDATE partner_intakes SET collection=$2 WHERE application_id=$1", view.ApplicationId, view)
	return err
}

func applyRouting(ctx context.Context, tx pgx.Tx, app uuid.UUID, routing *partnerpb.CollectionRouted) error {
	err := updateTask(ctx, tx, app, routing.RequirementId, routing.RequestRevision, func(task *partner.BankCollectionTask) error {
		return routed(task, routing)
	})
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrInvalid) {
		return err
	}
	if routing.Recipient != partnerpb.CollectionRouted_BORROWER_DIRECT || routing.TaskVersion < 2 || routing.RequestRevision < 1 || routing.RequirementId == "" {
		return err
	}
	// Older clients also emitted delegation withdrawals for ordinary bank info
	// requests. Those items have no routing projection in the partner dossier.
	var standard bool
	queryErr := tx.QueryRow(ctx, `SELECT EXISTS (
	    SELECT 1 FROM info_requests r JOIN partner_intakes i ON i.application_id=r.case_id
	    WHERE r.case_id=$1 AND (
	        r.requirements @> jsonb_build_array(jsonb_build_object('id', $2::text))
	        OR $2 IN (SELECT 'field:' || unnest(r.required_fields))
	        OR $2 IN (SELECT 'document:' || unnest(r.required_document_types))
	    )
	)`, app, routing.RequirementId).Scan(&standard)
	if queryErr != nil {
		return queryErr
	}
	if standard {
		return nil
	}
	return err
}

func routed(t *partner.BankCollectionTask, r *partnerpb.CollectionRouted) error {
	recipient := partner.BankCollectionTaskRecipient(r.GetRecipient().String())
	if !recipient.Valid() || r.GetTaskVersion() < 1 {
		return ErrInvalid
	}
	if t.RoutingVersion != nil {
		if *t.RoutingVersion > r.TaskVersion {
			return nil
		}
		if *t.RoutingVersion == r.TaskVersion && (t.Recipient == nil || *t.Recipient != recipient) {
			return ErrConflict
		}
	}
	t.Recipient = &recipient
	t.RoutingVersion = &r.TaskVersion
	return nil
}

func answered(t *partner.BankCollectionTask, a *partnerpb.CollectionAnswered) error {
	var doc *common.DocumentMetadata
	var value *partner.CollectionText
	switch answer := a.GetAnswer().(type) {
	case *partnerpb.CollectionAnswered_Document:
		var err error
		doc, err = document(answer.Document)
		if err != nil || t.Item.DocumentType == nil || doc.DocumentType != *t.Item.DocumentType || doc.RequirementId == nil || *doc.RequirementId != t.Item.RequirementId || !reflect.DeepEqual(doc.CoveragePeriod, t.Item.Period) {
			return ErrInvalid
		}
	case *partnerpb.CollectionAnswered_Text:
		if t.Item.Kind != partner.FIELD || strings.TrimSpace(answer.Text) == "" || utf8.RuneCountInString(answer.Text) > 8192 {
			return ErrInvalid
		}
		value = &partner.CollectionText{Value: answer.Text}
	default:
		return ErrInvalid
	}
	if t.Status == partner.BankCollectionTaskStatusANSWERED && (!reflect.DeepEqual(doc, t.Document) || !reflect.DeepEqual(value, t.Text)) {
		return ErrConflict
	}
	t.Document, t.Text, t.Status = doc, value, partner.BankCollectionTaskStatusANSWERED
	return nil
}

func document(d *commonpb.DocumentMetadata) (*common.DocumentMetadata, error) {
	id, err := uuid.Parse(d.GetDocumentId())
	typ := common.DocumentType(strings.TrimPrefix(d.GetDocumentType().String(), "DOCUMENT_TYPE_"))
	hash, hashErr := hex.DecodeString(d.GetSha256())
	if err != nil || id == uuid.Nil || !typ.Valid() || hashErr != nil || len(hash) != sha256.Size || d.GetUploadedAt() == nil || d.UploadedAt.CheckValid() != nil || strings.TrimSpace(d.FileName) == "" {
		return nil, ErrInvalid
	}
	v := common.DocumentMetadata{Id: id, DocumentType: typ, FileName: d.FileName, Sha256: d.Sha256, ContentType: d.ContentType, SizeBytes: d.SizeBytes, IsMock: d.IsMock, UploadedAt: d.UploadedAt.AsTime()}
	if d.RequirementId != "" {
		v.RequirementId = &d.RequirementId
	}
	if p := d.CoveragePeriod; p != nil {
		from, e := time.Parse(time.DateOnly, p.From)
		if e != nil {
			return nil, ErrInvalid
		}
		to, e := time.Parse(time.DateOnly, p.To)
		if e != nil || to.Before(from) {
			return nil, ErrInvalid
		}
		v.CoveragePeriod = &common.DatePeriod{From: types.Date{Time: from}, To: types.Date{Time: to}}
	}
	return &v, nil
}

func (r *Repository) Get(ctx context.Context, app uuid.UUID) (partner.BankCollection, error) {
	return load(ctx, r.db, app, false)
}

func (r *Repository) Document(ctx context.Context, app, id uuid.UUID) (*common.DocumentMetadata, error) {
	view, err := r.Get(ctx, app)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load intake document: %w", err)
	}
	for i := range view.SuppliedDocuments {
		if view.SuppliedDocuments[i].Id == id {
			return &view.SuppliedDocuments[i], nil
		}
	}
	for _, t := range view.Tasks {
		if t.Document != nil && t.Document.Id == id {
			return t.Document, nil
		}
	}
	return nil, nil
}
