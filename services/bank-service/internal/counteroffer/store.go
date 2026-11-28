// Package counteroffer owns bank-approved snapshots and authorized command results.
package counteroffer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

var (
	ErrNotFound    = errors.New("counteroffer not found")
	ErrInvalid     = errors.New("invalid counteroffer")
	ErrState       = errors.New("counteroffer state conflict")
	ErrVersion     = errors.New("counteroffer version conflict")
	ErrIdempotency = errors.New("counteroffer idempotency conflict")
	ErrForbidden   = errors.New("counteroffer assigned to another analyst")
)

const (
	BankTopic     = "partner.counteroffer.bank"
	RouteTopic    = "partner.counteroffer.client"
	DecisionTopic = "partner.counteroffer.decisions"
)

type Repository struct {
	db transaction.Queryer
	tx *transaction.Manager
}

func New(db transaction.Queryer, tx *transaction.Manager) *Repository { return &Repository{db, tx} }

// Load is used under the case lock by all writers. Readers get one atomic snapshot.
func Load(ctx context.Context, q transaction.Queryer, app uuid.UUID) (*pb.CounterofferReview, error) {
	var raw []byte
	err := q.QueryRow(ctx, "SELECT snapshot FROM bank_counteroffer_reviews WHERE application_id=$1", app).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := new(pb.CounterofferReview)
	if err = proto.Unmarshal(raw, v); err != nil {
		return nil, err
	}
	return v, nil
}

func Save(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview) error {
	raw, err := proto.Marshal(v)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE bank_counteroffer_reviews SET version=$2,snapshot=$3 WHERE application_id=$1`, app, v.Version, raw)
	return err
}

func Publish(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview) error {
	return partnerstream.Enqueue(ctx, q, BankTopic, &pb.PartnerEvent{AggregateId: app.String(), Payload: &pb.PartnerEvent_CounterofferStatePublished{CounterofferStatePublished: &pb.CounterofferStatePublished{Review: v}}})
}

// AddRevision preserves the previous immutable terms and reuses one negotiation per application.
// The caller has already validated and calculated the bank offer inside this transaction.
func AddRevision(ctx context.Context, q transaction.Queryer, app uuid.UUID, offer *commonpb.Offer, explanation string, source *string) (*pb.CounterofferReview, error) {
	return addRevision(ctx, q, app, offer, explanation, source, true)
}

func addRevision(ctx context.Context, q transaction.Queryer, app uuid.UUID, offer *commonpb.Offer, explanation string, source *string, publish bool) (*pb.CounterofferReview, error) {
	var aRaw, request []byte
	original := new(pb.CounterofferOriginalTerms)
	err := q.QueryRow(ctx, `SELECT partner_attribution,product_id::text,product_version,product_name,requested_amount_kopecks,requested_term_months,application_snapshot FROM cases WHERE id=$1`, app).Scan(&aRaw, &original.ProductId, &original.ProductVersion, &original.ProductName, newAmount(original), &original.TermMonths, &request)
	if err != nil {
		return nil, err
	}
	a := new(pb.Attribution)
	if err = protojson.Unmarshal(aRaw, a); err != nil || a.Channel != pb.Attribution_AGENT {
		return nil, ErrInvalid
	}
	// Decode only the credit request needed for the explicit safe projection; never copy the dossier.
	var snapshot struct {
		CreditRequest json.RawMessage `json:"credit_request"`
	}
	if err = json.Unmarshal(request, &snapshot); err != nil {
		return nil, err
	}
	original.FinancingMode = commonpb.FinancingMode_FINANCING_MODE_SINGLE
	if len(snapshot.CreditRequest) > 0 {
		cr := new(commonpb.CreditRequest)
		if err = protojson.Unmarshal(snapshot.CreditRequest, cr); err != nil {
			return nil, err
		}
		original.FinancingMode = cr.FinancingMode
		for _, s := range cr.Securities {
			original.SecurityKinds = append(original.SecurityKinds, s.Kind)
		}
	}
	v, err := Load(ctx, q, app)
	if errors.Is(err, ErrNotFound) {
		v = &pb.CounterofferReview{Version: 0, Route: &pb.CounterofferRoute{Version: 1, Recipient: pb.CounterofferRoute_PENDING, CheckedAt: timestamppb.Now()}}
		raw, _ := proto.Marshal(v)
		if _, err = q.Exec(ctx, `INSERT INTO bank_counteroffer_reviews(application_id,negotiation_id,version,snapshot) VALUES($1,$2,1,$3)`, app, uuid.New(), raw); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var negotiation string
	if err = q.QueryRow(ctx, "SELECT negotiation_id::text FROM bank_counteroffer_reviews WHERE application_id=$1", app).Scan(&negotiation); err != nil {
		return nil, err
	}
	pv := int64(1)
	if v.Current != nil {
		pv = v.Current.ProposalVersion + 1
		old := proto.Clone(v.Current).(*pb.CounterofferRevision)
		old.Status = pb.CounterofferStatus_COUNTEROFFER_STATUS_SUPERSEDED
		for i, r := range v.Revisions {
			if r.ProposalVersion == old.ProposalVersion {
				v.Revisions[i] = old
			}
		}
	}
	revision := &pb.CounterofferRevision{NegotiationId: negotiation, ApplicationId: app.String(), CaseId: a.CaseId, PartnerId: a.PartnerId, ProposalVersion: pv, Status: pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT, OriginalTerms: original, ProposedTerms: &pb.CounterofferTerms{ProductId: offer.ProductId, ProductVersion: offer.ProductVersion, ProductName: offer.ProductName, Amount: offer.Amount, TermMonths: offer.TermMonths, RateBps: offer.RateBps, CreditTerms: offer.CreditTerms}, BankExplanation: explanation, CreatedAt: timestamppb.Now(), ExpiresAt: offer.ExpiresAt, SourceOfferId: source}
	raw, err := proto.Marshal(revision)
	if err != nil {
		return nil, err
	}
	var generation, inputRevision int64
	if source == nil {
		err = q.QueryRow(ctx, "SELECT assessment_generation,scoring_input_revision FROM cases WHERE id=$1", app).Scan(&generation, &inputRevision)
	} else {
		err = q.QueryRow(ctx, `SELECT a.assessment_generation,a.input_revision FROM assessments a JOIN offers o ON o.case_id=a.case_id WHERE o.id=$1 AND a.created_at<=o.created_at ORDER BY a.assessment_generation DESC LIMIT 1`, offer.OfferId).Scan(&generation, &inputRevision)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrState
	}
	if err != nil {
		return nil, err
	}
	_, err = q.Exec(ctx, `INSERT INTO bank_counteroffer_revisions(negotiation_id,proposal_version,bank_offer_id,snapshot,assessment_generation,input_revision) VALUES($1,$2,$3,$4,$5,$6)`, negotiation, pv, offer.OfferId, raw, generation, inputRevision)
	if err != nil {
		return nil, err
	}
	if _, err = q.Exec(ctx, `UPDATE offers SET status='NEGOTIATION' WHERE id=$1 AND status='AVAILABLE'`, offer.OfferId); err != nil {
		return nil, err
	}
	v.Current = revision
	v.Revisions = append(v.Revisions, proto.Clone(revision).(*pb.CounterofferRevision))
	v.Version++
	if err = Save(ctx, q, app, v); err != nil {
		return nil, err
	}
	if publish {
		return v, Publish(ctx, q, app, v)
	}
	return v, nil
}

func newAmount(v *pb.CounterofferOriginalTerms) *int64 {
	v.Amount = &commonpb.Money{Currency: "RUB"}
	return &v.Amount.AmountKopecks
}

// Get translates the protobuf snapshot with explicit enum normalization. int64 protobuf
// JSON strings are accepted by the HTTP decoder below as numbers after conversion.
func Get(ctx context.Context, q transaction.Queryer, app uuid.UUID) (partner.BankCounterofferReview, error) {
	var raw []byte
	var cv int64
	err := q.QueryRow(ctx, `SELECT r.snapshot,c.version FROM bank_counteroffer_reviews r JOIN cases c ON c.id=r.application_id WHERE r.application_id=$1`, app).Scan(&raw, &cv)
	if errors.Is(err, pgx.ErrNoRows) {
		return partner.BankCounterofferReview{}, ErrNotFound
	}
	if err != nil {
		return partner.BankCounterofferReview{}, err
	}
	v := new(pb.CounterofferReview)
	if err = proto.Unmarshal(raw, v); err != nil {
		return partner.BankCounterofferReview{}, err
	}
	review, err := HTTPReview(v)
	if err != nil {
		return partner.BankCounterofferReview{}, err
	}
	next := partner.WAITFORAGENT
	switch {
	case v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED:
		next = partner.OFFERISSUED
	case v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED || v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_CHANGES_REQUESTED:
		next = partner.REVISETERMS
	case v.Route.GetRecipient() == pb.CounterofferRoute_BLOCKED:
		next = partner.RESTOREAGENTACCESS
	case v.Route.GetRecipient() == pb.CounterofferRoute_PENDING:
		next = partner.WAITFORROUTING
	}
	for i := len(v.Decisions) - 1; i >= 0; i-- {
		d := v.Decisions[i]
		if d.ProposalVersion == v.Current.ProposalVersion && d.Result == pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE && v.Current.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED {
			next = partner.REVISETERMS
			break
		}
	}
	return partner.BankCounterofferReview{CaseVersion: cv, Review: review, NextAction: next}, nil
}

func HTTPReview(v *pb.CounterofferReview) (partner.CounterofferReview, error) {
	raw, err := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(v)
	if err != nil {
		return partner.CounterofferReview{}, err
	}
	var obj any
	if err = json.Unmarshal(raw, &obj); err != nil {
		return partner.CounterofferReview{}, err
	}
	normalize(obj)
	raw, err = json.Marshal(obj)
	if err != nil {
		return partner.CounterofferReview{}, err
	}
	var out partner.CounterofferReview
	err = json.Unmarshal(raw, &out)
	return out, err
}

func normalize(v any) {
	switch x := v.(type) {
	case map[string]any:
		for key, value := range x {
			if key == "security_kinds" {
				if values, ok := value.([]any); ok {
					for i, value := range values {
						if s, ok := value.(string); ok {
							values[i] = strings.TrimPrefix(s, "SECURITY_KIND_")
						}
					}
				}
			}
			if s, ok := value.(string); ok {
				// Convert enum fields only. Explanations, comments and descriptions must
				// retain their exact content, including enum-like prefixes.
				var prefix string
				switch key {
				case "status":
					prefix = "COUNTEROFFER_STATUS_"
				case "action":
					prefix = "COUNTEROFFER_ACTION_"
				case "result":
					prefix = "COUNTEROFFER_DECISION_RESULT_"
				case "block_reason":
					prefix = "COUNTEROFFER_BLOCK_REASON_"
				case "financing_mode":
					prefix = "FINANCING_MODE_"
				case "kind":
					prefix = "SECURITY_KIND_"
				case "repayment_method":
					prefix = "REPAYMENT_METHOD_"
				case "interest_day_count":
					prefix = "INTEREST_DAY_COUNT_"
				}
				if prefix != "" {
					x[key] = strings.TrimPrefix(s, prefix)
				}
				switch key {
				case "version", "proposal_version", "product_version", "amount_kopecks", "payment_limit_kopecks", "payment_kopecks", "principal_kopecks", "interest_kopecks", "balance_kopecks":
					x[key] = json.Number(s)
				}
			} else {
				normalize(value)
			}
		}
		if x["block_reason"] == "UNSPECIFIED" {
			delete(x, "block_reason")
		}
	case []any:
		for _, value := range x {
			normalize(value)
		}
	}
}
