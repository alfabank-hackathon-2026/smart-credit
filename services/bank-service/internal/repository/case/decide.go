package caserepository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/loanstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	assessmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/validation"
)

const outcomeCounter = "COUNTER"

func (r *Repository) PrepareDecision(ctx context.Context, in decide.Input) (decide.Preview, bool) {
	q := transaction.QueryerFromContext(ctx, r.db)
	var status model.CaseStatus
	var assignee *uuid.UUID
	var version int64
	var company, documents []byte
	var purpose, requestedProductName string
	var dossier decisionDossier
	err := q.QueryRow(ctx, previewDecisionCase, in.CaseID).Scan(
		&status, &assignee, &version, &company, &documents, &purpose, &requestedProductName,
		&dossier.referenceDate, &dossier.policy, &dossier.purposes, &dossier.documents,
		&dossier.minAmount, &dossier.maxAmount, &dossier.minTerm, &dossier.maxTerm, &dossier.amount, &dossier.term, &dossier.purposeDescription,
	)
	if err != nil || assignee == nil || *assignee != in.AnalystID ||
		status != model.CaseStatusManualReview || version != in.ExpectedVersion {
		return decide.Preview{}, false
	}
	preview := decide.Preview{RequestedProductName: requestedProductName}
	if in.Outcome == "APPROVE" || in.Outcome == outcomeCounter {
		product, err := r.validateDecisionOffer(ctx, in, time.Now().UTC())
		if err != nil {
			return decide.Preview{}, false
		}
		preview.OfferedProductName = product.name
	}
	return preview, true
}

type decisionProduct struct {
	version                                                                  int64
	name                                                                     string
	purposes, documents                                                      []string
	minAmount, maxAmount                                                     int64
	minTerm, maxTerm, gradeARate, gradeBRate, minAge, ratio, maxOverdue, ttl int
	policy                                                                   string
}

type decisionDossier struct {
	purposeDescription           string
	referenceDate                *time.Time
	policy                       string
	purposes, documents          []string
	minAmount, maxAmount, amount int64
	minTerm, maxTerm, term       int32
}

func (d decisionDossier) product() validation.Product {
	return validation.Product{
		Found: true, PolicyVersion: d.policy, PurposeTags: d.purposes,
		RequiredDocumentTypes: d.documents, MinAmountKopecks: d.minAmount, MaxAmountKopecks: d.maxAmount,
		MinTermMonths: d.minTerm, MaxTermMonths: d.maxTerm,
	}
}

func (r *Repository) Decide(ctx context.Context, in decide.Input) (model.Case, error) {
	q := transaction.QueryerFromContext(ctx, r.db)
	replay, err := reserveDecision(ctx, q, in)
	if err != nil {
		return model.Case{}, err
	}
	if replay != nil {
		return *replay, nil
	}

	var status model.CaseStatus
	var assignee *uuid.UUID
	var version int64
	var company, documents []byte
	var purpose string
	var dossier decisionDossier

	err = q.QueryRow(ctx, lockDecisionCase, in.CaseID).Scan(&status, &assignee, &version, &company, &documents, &purpose,
		&dossier.referenceDate, &dossier.policy, &dossier.purposes, &dossier.documents,
		&dossier.minAmount, &dossier.maxAmount, &dossier.minTerm, &dossier.maxTerm, &dossier.amount, &dossier.term, &dossier.purposeDescription)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Case{}, decide.ErrNotFound
	}
	if err != nil {
		return model.Case{}, fmt.Errorf("lock decision case: %w", err)
	}
	if assignee == nil || *assignee != in.AnalystID {
		return model.Case{}, decide.ErrForbidden
	}
	if status != model.CaseStatusManualReview || version != in.ExpectedVersion {
		return model.Case{}, decide.ErrConflict
	}

	now := time.Now().UTC()
	decisionID := uuid.New()
	clientText := in.PublicReason
	if strings.TrimSpace(in.ClientText) != "" {
		clientText = in.ClientText
	}
	var offer *commonpb.Offer
	var request *commonpb.InfoRequest
	var publicReason any
	var nextStatus model.CaseStatus
	var negotiating bool

	switch in.Outcome {
	case "APPROVE", outcomeCounter:
		offer, nextStatus, err = r.insertDecisionOffer(ctx, q, in, decisionID, now, clientText)
		if err != nil {
			return model.Case{}, err
		}
		if in.RenderExplanation {
			clientText = offer.Explanation
		}
		publicReason = nullableReason(clientText)
		negotiating, err = r.startCounterofferReview(ctx, q, in, offer)
		if err != nil {
			return model.Case{}, err
		}
		if negotiating {
			nextStatus = model.CaseStatusAgentNegotiation
			publicReason = nil
		}
	case "REQUEST_INFO":
		request, err = insertDecisionInfoRequest(ctx, q, in, decisionID, now, dossier, company, documents, purpose)
		if err != nil {
			return model.Case{}, err
		}
		nextStatus = model.CaseStatusNeedsInfo
		publicReason = in.InfoRequest.Message
	case "REJECT":
		if in.RenderExplanation {
			clientText = decide.Explanation(in, "")
		}
		nextStatus = model.CaseStatusRejected
		publicReason = clientText
		_, err = q.Exec(ctx, insertDecision, decisionID, in.CaseID, in.AnalystID, in.Outcome, in.Comment, clientText, nil, nil, nil)
		if err != nil {
			return model.Case{}, fmt.Errorf("insert decision: %w", err)
		}
	}
	_, err = q.Exec(ctx, updateDecisionCase, in.CaseID, string(nextStatus), in.Outcome, publicReason)
	if err != nil {
		return model.Case{}, fmt.Errorf("update decision case: %w", err)
	}
	details, _ := json.Marshal(map[string]any{"from_status": "MANUAL_REVIEW", "to_status": nextStatus, "outcome": in.Outcome, "decision_id": decisionID, "comment": in.Comment})
	_, err = q.Exec(ctx, insertDecisionAudit, uuid.New(), in.CaseID, version+1, in.AnalystID, in.Outcome, string(details))
	if err != nil {
		return model.Case{}, fmt.Errorf("audit decision: %w", err)
	}
	eventID := uuid.New()
	reason := ""
	if publicReason != nil {
		reason = publicReason.(string)
	}
	payload, err := publicstate.Decision(eventID, in.CaseID, version+1, now, in.Outcome, reason, offer, request)
	if negotiating {
		payload, err = publicstate.TermsNegotiation(eventID, in.CaseID, version+1, now)
	}
	if err != nil {
		return model.Case{}, fmt.Errorf("encode decision event: %w", err)
	}
	if request != nil && in.InfoRequest.V2 {
		checked := validation.Evaluate(validation.Snapshot{
			CompanyJSON: company, DocumentsJSON: documents, ReferenceDate: dossier.referenceDate,
			AmountKopecks: dossier.amount, TermMonths: dossier.term, PurposeTag: purpose, PurposeDescription: dossier.purposeDescription,
		}, dossier.product())
		payload, err = publicstate.WithRequirements(payload, checked.Plan, request.Requirements)
		if err != nil {
			return model.Case{}, fmt.Errorf("add decision requirements: %w", err)
		}
	}
	_, err = publicstate.Publish(ctx, q, eventID, in.CaseID.String(), version+1, payload)
	if err != nil {
		return model.Case{}, fmt.Errorf("write decision outbox: %w", err)
	}
	return r.saveDecisionResponse(ctx, q, in)
}

func reserveDecision(ctx context.Context, q transaction.Queryer, in decide.Input) (*model.Case, error) {
	serialized, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("encode decision request: %w", err)
	}

	hash := sha256.Sum256(serialized)
	var reserved int
	err = q.QueryRow(ctx, reserveDecisionKey, in.AnalystID, decisionRoute, in.IdempotencyKey, hash[:]).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		var oldHash, body []byte
		if err = q.QueryRow(ctx, readDecisionKey, in.AnalystID, decisionRoute, in.IdempotencyKey).Scan(&oldHash, &body); err != nil {
			return nil, fmt.Errorf("read decision replay: %w", err)
		}
		if !bytes.Equal(hash[:], oldHash) {
			return nil, decide.ErrIdempotencyConflict
		}
		var result model.Case
		if err = json.Unmarshal(body, &result); err != nil {
			return nil, fmt.Errorf("decode decision replay: %w", err)
		}

		return &result, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reserve decision key: %w", err)
	}
	return nil, nil
}

func (r *Repository) insertDecisionOffer(ctx context.Context, q transaction.Queryer, in decide.Input, decisionID uuid.UUID, now time.Time, clientText string) (*commonpb.Offer, model.CaseStatus, error) {
	term, rate := in.Offer.TermMonths, in.Offer.RateBPS
	if term <= 0 || term > math.MaxInt32 || rate < 0 || rate > math.MaxInt32 {
		return nil, "", fmt.Errorf("%w: invalid offer terms", decide.ErrValidation)
	}
	p, err := r.validateDecisionOffer(ctx, in, now)
	if err != nil {
		return nil, "", err
	}
	kind := model.CaseStatusOffer
	offerKind := commonpb.OfferKind_OFFER_KIND_OFFER
	if in.Outcome == outcomeCounter {
		kind = model.CaseStatusCounterOffer
		offerKind = commonpb.OfferKind_OFFER_KIND_COUNTER_OFFER
	}
	offerID := uuid.New()
	expires := now.Add(time.Duration(p.ttl) * time.Hour)
	var explanation string
	if in.RenderExplanation {
		clientText = decide.Explanation(in, p.name)
	}
	if in.RenderExplanation || in.Outcome == outcomeCounter || in.ClientText != "" {
		explanation = clientText
	}
	_, err = q.Exec(ctx, insertDecision, decisionID, in.CaseID, in.AnalystID, in.Outcome, in.Comment, nullableReason(clientText), in.Offer.ProductID, p.version, p.version)
	if err != nil {
		return nil, "", fmt.Errorf("insert decision: %w", err)
	}
	_, err = q.Exec(ctx, insertDecisionOffer, offerID, in.CaseID, decisionID, string(kind), in.Offer.ProductID, p.version, p.name, in.Offer.AmountKopecks, in.Offer.TermMonths, in.Offer.RateBPS, explanation, expires)
	if err != nil {
		return nil, "", fmt.Errorf("insert offer: %w", err)
	}
	offer := &commonpb.Offer{OfferId: offerID.String(), Kind: offerKind, Amount: &commonpb.Money{AmountKopecks: in.Offer.AmountKopecks, Currency: "RUB"}, TermMonths: int32(term), RateBps: int32(rate), ExpiresAt: timestamppb.New(expires), Explanation: explanation, ProductId: in.Offer.ProductID.String(), ProductVersion: p.version, ProductName: p.name}
	terms := domain.SingleTerms()
	if in.Offer.CreditTerms != nil {
		terms = *in.Offer.CreditTerms
	}
	var requestedMode string
	var assessmentDate time.Time
	terms, assessmentDate, err = calculatedTerms(ctx, q, in, terms)
	if err != nil {
		return nil, "", err
	}

	if err = q.QueryRow(ctx, "SELECT COALESCE(application_snapshot->'credit_request'->>'financing_mode','FINANCING_MODE_SINGLE') FROM cases WHERE id=$1", in.CaseID).Scan(&requestedMode); err != nil {
		return nil, "", err
	}
	if in.Offer.CreditTerms == nil && requestedMode != "FINANCING_MODE_SINGLE" {
		return nil, "", fmt.Errorf("%w: credit_terms обязательны для нового режима", decide.ErrValidation)
	}
	if err = terms.Validate(now, in.Offer.TermMonths); err != nil {
		return nil, "", fmt.Errorf("%w: %w", decide.ErrValidation, err)
	}
	var modes, kinds []string
	if err = q.QueryRow(ctx, "SELECT financing_modes,security_kinds FROM products WHERE id=$1 AND version=$2", in.Offer.ProductID, p.version).Scan(&modes, &kinds); err != nil {
		return nil, "", err
	}
	if modes == nil {
		modes = []string{"SINGLE"}
	}
	supports := func(values []string, want string) bool {
		for _, v := range values {
			if v == want {
				return true
			}
		}
		return false
	}
	if !supports(modes, terms.Mode) {
		return nil, "", fmt.Errorf("%w: режим недоступен для продукта", decide.ErrValidation)
	}
	for _, security := range terms.SecurityRequirements {
		if !supports(kinds, security.Kind) {
			return nil, "", fmt.Errorf("%w: обеспечение недоступно для продукта", decide.ErrValidation)
		}
	}
	raw, encodeErr := json.Marshal(terms)
	if encodeErr != nil {
		return nil, "", encodeErr
	}
	if _, err = q.Exec(ctx, "UPDATE offers SET credit_terms=$2,expires_at=LEAST(expires_at,$3) WHERE id=$1", offerID, raw, creditcalc.MonthDate(assessmentDate, 1)); err != nil {
		return nil, "", err
	}
	if firstDue := creditcalc.MonthDate(assessmentDate, 1); firstDue.Before(expires) {
		offer.ExpiresAt = timestamppb.New(firstDue)
	}
	offer.CreditTerms, err = loanstate.Terms(terms)
	if err != nil {
		return nil, "", err
	}
	return offer, kind, nil
}

func insertDecisionInfoRequest(ctx context.Context, q transaction.Queryer, in decide.Input, decisionID uuid.UUID, now time.Time, dossier decisionDossier, company, documents []byte, purpose string) (*commonpb.InfoRequest, error) {
	if in.InfoRequest.V2 != (dossier.policy != "") {
		return nil, &requirements.RuleError{Code: requirements.UnknownRequirement}
	}
	requestID := uuid.New()
	var selected []*commonpb.Requirement
	var plan *commonpb.RequirementsPlan
	var data []byte
	var err error
	if in.InfoRequest.V2 {
		checked := validation.Evaluate(validation.Snapshot{
			CompanyJSON: company, DocumentsJSON: documents, ReferenceDate: dossier.referenceDate,
			AmountKopecks: dossier.amount, TermMonths: dossier.term, PurposeTag: purpose, PurposeDescription: dossier.purposeDescription,
		}, dossier.product())
		plan = checked.Plan
		selected, err = requirements.SelectRequest(plan, in.InfoRequest.RequirementIDs)
		if err != nil {
			return nil, err
		}
		data, err = encodeDecisionRequirements(selected)
		if err != nil {
			return nil, err
		}
	}
	_, err = q.Exec(ctx, insertDecision, decisionID, in.CaseID, in.AnalystID, in.Outcome, in.Comment, nil, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("insert decision: %w", err)
	}
	if in.InfoRequest.V2 {
		_, err = q.Exec(ctx, insertDecisionV2Info, requestID, in.CaseID, decisionID, in.InfoRequest.Message, string(data))
	} else {
		_, err = q.Exec(ctx, insertDecisionInfo, requestID, in.CaseID, decisionID, in.InfoRequest.Message, in.InfoRequest.RequiredFields, in.InfoRequest.RequiredDocumentTypes)
	}
	if err != nil {
		return nil, fmt.Errorf("insert info request: %w", err)
	}
	request := &commonpb.InfoRequest{RequestId: requestID.String(), Message: in.InfoRequest.Message, CreatedAt: timestamppb.New(now)}
	for _, field := range in.InfoRequest.RequiredFields {
		request.RequiredFields = append(request.RequiredFields, commonpb.InfoField(commonpb.InfoField_value["INFO_FIELD_"+field]))
	}
	for _, doc := range in.InfoRequest.RequiredDocumentTypes {
		request.RequiredDocumentTypes = append(request.RequiredDocumentTypes, commonpb.DocumentType(commonpb.DocumentType_value["DOCUMENT_TYPE_"+doc]))
	}
	if in.InfoRequest.V2 {
		request.Requirements = selected
	}
	return request, nil
}

func nullableReason(reason string) any {
	if reason == "" {
		return nil
	}
	return reason
}

func (r *Repository) validateDecisionOffer(ctx context.Context, in decide.Input, now time.Time) (decisionProduct, error) {
	q := transaction.QueryerFromContext(ctx, r.db)
	checkedVersion, err := assessmentrepository.CheckCurrentOffer(ctx, q, in.CaseID, in.Offer.ProductID, creditcalc.Terms{AmountKopecks: in.Offer.AmountKopecks, TermMonths: in.Offer.TermMonths, RateBPS: in.Offer.RateBPS}, now)
	if err != nil {
		return decisionProduct{}, fmt.Errorf("%w: %w", decide.ErrValidation, err)
	}
	var p decisionProduct
	err = q.QueryRow(ctx, loadDecisionProduct, in.Offer.ProductID).Scan(&p.version, &p.name, &p.purposes, &p.documents, &p.minAmount, &p.maxAmount, &p.minTerm, &p.maxTerm, &p.gradeARate, &p.gradeBRate, &p.minAge, &p.ratio, &p.maxOverdue, &p.ttl, &p.policy)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && p.version != checkedVersion {
		return decisionProduct{}, fmt.Errorf("%w: ASSESSMENT_STALE", decide.ErrValidation)
	}
	return p, err
}

func encodeDecisionRequirements(items []*commonpb.Requirement) ([]byte, error) {
	raw := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		data, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(item)
		if err != nil {
			return nil, err
		}
		raw = append(raw, data)
	}
	return json.Marshal(raw)
}

func calculatedTerms(ctx context.Context, q transaction.Queryer, in decide.Input, terms domain.Terms) (domain.Terms, time.Time, error) {
	var assessmentDate time.Time
	var assessmentInput []byte
	var err error
	if err = q.QueryRow(ctx, "SELECT assessment_as_of,assessment_input FROM cases WHERE id=$1", in.CaseID).Scan(&assessmentDate, &assessmentInput); err != nil {
		return terms, time.Time{}, err
	}
	var submission struct {
		Preferences struct {
			MaxPayment *int64 `json:"max_payment_kopecks"`
		} `json:"preferences"`
	}
	if err = json.Unmarshal(assessmentInput, &submission); err != nil {
		return terms, time.Time{}, err
	}
	if terms.Mode != domain.ModeSingle {
		return terms, time.Time{}, fmt.Errorf("%w: LINE_SCHEDULE_UNDEFINED", decide.ErrValidation)
	}
	calculated, calcErr := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: in.Offer.AmountKopecks, TermMonths: in.Offer.TermMonths, RateBPS: in.Offer.RateBPS}, assessmentDate)
	if calcErr != nil {
		return terms, time.Time{}, calcErr
	}
	terms.ScheduleDate = calculated.ScheduleDate
	terms.PaymentSchedule = calculated.Payments
	terms.PaymentLimit = submission.Preferences.MaxPayment

	return terms, assessmentDate, nil
}

func (r *Repository) startCounterofferReview(ctx context.Context, q transaction.Queryer, in decide.Input, offer *commonpb.Offer) (bool, error) {
	if !r.counterofferEnabled || in.Outcome != outcomeCounter {
		return false, nil
	}
	var attributed bool
	if err := q.QueryRow(ctx, `SELECT COALESCE(partner_attribution->>'channel'='AGENT',false) FROM cases WHERE id=$1`, in.CaseID).Scan(&attributed); err != nil {
		return false, err
	}
	if !attributed {
		return false, nil
	}
	_, err := counteroffer.AddRevision(ctx, q, in.CaseID, offer, in.PublicReason, nil)
	return err == nil, err
}

func (r *Repository) saveDecisionResponse(ctx context.Context, q transaction.Queryer, in decide.Input) (model.Case, error) {
	result, found, err := r.GetCase(ctx, in.CaseID)
	if err != nil {
		return model.Case{}, err
	}
	if !found {
		return model.Case{}, decide.ErrNotFound
	}
	body, err := json.Marshal(result)
	if err != nil {
		return model.Case{}, fmt.Errorf("encode decision response: %w", err)
	}
	_, err = q.Exec(ctx, saveDecisionKey, in.AnalystID, decisionRoute, in.IdempotencyKey, body, fmt.Sprintf("\"%d\"", result.Version), in.CaseID)
	if err != nil {
		return model.Case{}, fmt.Errorf("save decision response: %w", err)
	}
	return result, nil
}
