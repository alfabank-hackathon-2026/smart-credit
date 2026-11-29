package partnerintake_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated/origination"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http"
	doc "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/case/document"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/partnercollection"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/partnerintake"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

type roles struct{ analyst uuid.UUID }

func (r roles) Verify(_ context.Context, s string) (jwt.Principal, error) {
	return jwt.Principal{UserID: r.analyst, Role: s}, nil
}

type noFormalSubmission struct{}

func (noFormalSubmission) Execute(context.Context, getcase.Input) (getcase.Output, error) {
	return getcase.Output{}, getcase.ErrNotFound
}

func setupDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "intake_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("missing migrations", err)
	}
	for _, f := range files {
		raw, e := os.ReadFile(f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = pool.Exec(ctx, strings.Split(string(raw), "-- +goose Down")[0]); e != nil {
			t.Fatalf("%s: %v", f, e)
		}
	}
	return pool
}

type bankTestClient struct {
	t      *testing.T
	server *httptest.Server
}

func (b bankTestClient) request(method, path, role, key string, input any, status int) []byte {
	b.t.Helper()
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			b.t.Fatal(err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, b.server.URL+path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+role)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := b.server.Client().Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		b.t.Fatalf("%s %s got %d: %s (%v)", method, path, res.StatusCode, data, err)
	}
	return data
}

func TestConfirmedIntakeBeforeSubmission(t *testing.T) {
	db := setupDatabase(t)
	repo := partnerintake.New(db)
	ctx := context.Background()
	app, org := uuid.New(), uuid.New()
	now := timestamppb.New(time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC))
	options := partnercheck.Options(now.AsTime())
	statement, err := partnercheck.ToProto(options[0].Item)
	if err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF")
	hash := sha256.Sum256(pdf)
	metadata := func(kind commonpb.DocumentType, name string) *commonpb.DocumentMetadata {
		return &commonpb.DocumentMetadata{DocumentId: uuid.NewString(), DocumentType: kind, FileName: name, Sha256: hex.EncodeToString(hash[:]), UploadedAt: now, IsMock: true}
	}
	plan := metadata(commonpb.DocumentType_DOCUMENT_TYPE_BUSINESS_PLAN, "plan-demo.pdf")
	private := metadata(commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT, "bank-only.pdf")
	private.RequirementId, private.CoveragePeriod = statement.RequirementId, statement.Period
	intake := &partnerpb.PartnerIntakeSubmitted{Company: &commonpb.CompanySnapshot{Inn: "7707083893", Name: "Example Bakery"}, Attribution: &partnerpb.Attribution{Channel: partnerpb.Attribution_AGENT, ApplicationId: app.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: now}, OrgId: org.String(), ProductId: uuid.NewString(), ProductVersion: 1, DossierVersion: 3, SuppliedDocuments: []*commonpb.DocumentMetadata{plan}, RequestFromClient: []*partnerpb.CollectionSelector{statement}}
	for _, option := range options {
		s, err := partnercheck.ToProto(option.Item)
		if err != nil {
			t.Fatal(err)
		}
		intake.CollectionOptions = append(intake.CollectionOptions, s)
	}
	deliver := func(e *partnerpb.PartnerEvent) {
		t.Helper()
		e.AggregateId = app.String()
		if err := repo.Handle(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	e := &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_IntakeSubmitted{IntakeSubmitted: intake}}
	deliver(e)
	deliver(e)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		valid := strings.HasSuffix(r.URL.Path, "/"+plan.DocumentId+"/content") || strings.HasSuffix(r.URL.Path, "/"+private.DocumentId+"/content")
		if !valid || !strings.HasPrefix(r.URL.Path, "/internal/client/applications/"+app.String()+"/documents/") || r.Header.Get("Authorization") != "Bearer ANALYST" {
			t.Error("invalid storage scope")
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write(pdf)
	}))
	defer upstream.Close()
	handler := api.New(slog.Default(), db, time.Second, nil, nil, nil, nil, nil, nil, nil, doc.New(noFormalSubmission{}, upstream.URL, time.Second, repo), partnercollection.New(repo))
	server := httptest.NewServer(auth.RequireEmployee(roles{uuid.New()}, handler))
	defer server.Close()
	call := (bankTestClient{t: t, server: server}).request
	base := "/backoffice/applications/" + app.String()
	collection := base + "/partner-collection"
	assertIntakeSummary(t, call("GET", "/backoffice/partner-intakes", "ANALYST", "", nil, 200), app, intake.Company)
	if !bytes.Equal(call("GET", base+"/documents/"+plan.DocumentId+"/content", "ANALYST", "", nil, 200), pdf) {
		t.Fatal("original not delivered")
	}
	call("GET", collection, "ADMIN", "", nil, 403)
	key := uuid.NewString()
	first := call("POST", collection+"/requests", "ANALYST", key, options[0].Item, 200)
	call("POST", collection+"/requests", "ANALYST", key, options[1].Item, 409)
	deliver(&partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CollectionRouted{CollectionRouted: &partnerpb.CollectionRouted{ApplicationId: app.String(), RequirementId: statement.RequirementId, RequestRevision: 1, TaskVersion: 2, Recipient: partnerpb.CollectionRouted_BORROWER_DIRECT}}})
	answer := &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CollectionAnswered{CollectionAnswered: &partnerpb.CollectionAnswered{ApplicationId: app.String(), RequirementId: statement.RequirementId, RequestRevision: 1, Answer: &partnerpb.CollectionAnswered_Document{Document: private}}}}
	deliver(answer)
	deliver(answer)
	var view partner.BankCollection
	if err = json.Unmarshal(call("GET", collection, "ANALYST", "", nil, 200), &view); err != nil || len(view.Tasks) != 1 || view.Tasks[0].Status != partner.BankCollectionTaskStatusANSWERED || view.Tasks[0].Document.FileName != "bank-only.pdf" || *view.Tasks[0].Recipient != partner.BankCollectionTaskRecipientBORROWERDIRECT {
		t.Fatalf("invalid bank view: %+v, %v", view, err)
	}
	path := base + "/documents/" + private.DocumentId + "/content"
	if !bytes.Equal(call("GET", path, "ANALYST", "", nil, 200), pdf) {
		t.Fatal("private file not delivered")
	}
	call("GET", path, "AGENT", "", nil, 403)
	call("GET", "/backoffice/applications/"+uuid.NewString()+"/documents/"+private.DocumentId+"/content", "ANALYST", "", nil, 404)
	if !bytes.Equal(call("POST", collection+"/requests", "ANALYST", key, options[0].Item, 200), first) {
		t.Fatal("idempotent response changed")
	}
	call("POST", collection+"/requests", "ANALYST", uuid.NewString(), options[1].Item, 200)
	call("POST", collection+"/requests", "ANALYST", uuid.NewString(), options[0].Item, 200)
	deliver(answer)
	after, err := repo.Get(ctx, app)
	if err != nil || len(after.Tasks) != 2 || after.Tasks[0].RequestRevision != 2 || after.Tasks[0].Status != partner.BankCollectionTaskStatusOPEN {
		t.Fatalf("stale delivery reopened or closed request: %+v, %v", after, err)
	}
	var requests, earnings int
	err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM partner_stream_outbox WHERE topic=$1),(SELECT count(*) FROM partner_event_outbox WHERE topic=$2)`, partnerintake.RequestTopic, "partner.settlements.bank").Scan(&requests, &earnings)
	if err != nil || requests != 3 || earnings != 1 {
		t.Fatalf("outbox requests/qualifications=%d/%d: %v", requests, earnings, err)
	}
	t.Logf("initial and private PDFs opened before formal submission, %d request revisions and %d qualification", requests, earnings)
}

// A dossier prepared in September and accepted in October still permits August's statement.
func TestFrozenChecklistAcrossMonthAndLegacyIntake(t *testing.T) {
	db := setupDatabase(t)
	repo := partnerintake.New(db)
	ctx := context.Background()
	confirmed := timestamppb.New(time.Date(2026, 10, 1, 0, 1, 0, 0, time.UTC))
	prepared := confirmed.AsTime().Add(-2 * time.Minute)
	actor := uuid.New()
	createdOptions := partnercheck.Options(prepared)
	august, err := partnercheck.ToProto(createdOptions[0].Item)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(options, requested []*partnerpb.CollectionSelector) (uuid.UUID, error) {
		t.Helper()
		id := uuid.New()
		p := &partnerpb.PartnerIntakeSubmitted{
			Company:     &commonpb.CompanySnapshot{Inn: "7707083893"},
			Attribution: &partnerpb.Attribution{ApplicationId: id.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), Channel: partnerpb.Attribution_AGENT, FixedAt: confirmed},
			OrgId:       uuid.NewString(), ProductId: uuid.NewString(), ProductVersion: 1, DossierVersion: 2, RequestFromClient: requested, CollectionOptions: options,
		}
		return id, repo.Handle(ctx, &partnerpb.PartnerEvent{AggregateId: id.String(), Payload: &partnerpb.PartnerEvent_IntakeSubmitted{IntakeSubmitted: p}})
	}
	id, err := submit([]*partnerpb.CollectionSelector{august}, nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := repo.Get(ctx, id)
	if err != nil || len(view.RequestFromClient) != 0 || view.CollectionOptions == nil || len(*view.CollectionOptions) != 1 {
		t.Fatal("missing frozen options", err)
	}
	if _, err = repo.Request(ctx, id, actor, uuid.New(), partnercheck.Options(confirmed.AsTime())[0].Item); !errors.Is(err, partnerintake.ErrInvalid) {
		t.Fatal("accepted wrong but canonically valid month", err)
	}
	if _, err = repo.Request(ctx, id, actor, uuid.New(), createdOptions[0].Item); err != nil {
		t.Fatal("frozen month rejected", err)
	}
	// A legacy packet without options supports only declarations that were actually delivered.
	legacy, err := submit(nil, []*partnerpb.CollectionSelector{august})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Request(ctx, legacy, actor, uuid.New(), createdOptions[0].Item); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Request(ctx, legacy, actor, uuid.New(), createdOptions[1].Item); !errors.Is(err, partnerintake.ErrInvalid) {
		t.Fatal("invented a legacy option", err)
	}
	// The same fail-closed policy applies to rows written before option persistence existed.
	if _, err = db.Exec(ctx, `UPDATE partner_intakes SET collection=collection-'collection_options' WHERE application_id=$1`, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Request(ctx, legacy, actor, uuid.New(), createdOptions[1].Item); !errors.Is(err, partnerintake.ErrInvalid) {
		t.Fatal("invented option on persisted legacy row", err)
	}
	if _, err = repo.Request(ctx, legacy, actor, uuid.New(), createdOptions[0].Item); err != nil {
		t.Fatal(err)
	}
	undeclared, err := partnercheck.ToProto(createdOptions[1].Item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = submit([]*partnerpb.CollectionSelector{august}, []*partnerpb.CollectionSelector{undeclared}); !errors.Is(err, partnerintake.ErrInvalid) {
		t.Fatal("accepted declaration outside the frozen checklist", err)
	}
}

func assertIntakeSummary(t *testing.T, raw []byte, app uuid.UUID, company *commonpb.CompanySnapshot) {
	t.Helper()
	var queue origination.BankPartnerIntakePage
	if err := json.Unmarshal(raw, &queue); err != nil {
		t.Fatal(err)
	}
	if len(queue.Items) != 1 {
		t.Fatalf("expected one intake, got %d", len(queue.Items))
	}
	row := queue.Items[0]
	if row.ApplicationId != app || row.CompanyName == nil || *row.CompanyName != company.Name ||
		row.CompanyInn == nil || *row.CompanyInn != company.Inn || row.ReceivedAt.IsZero() || row.ProductName != nil {
		t.Fatalf("unexpected intake summary: %+v", row)
	}
}
