package bankevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	assistanceapi "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
)

var ErrEventConflict = errors.New("bank event ID or aggregate version conflicts with a different event")

var errOrphanApplicationEvent = errors.New("bank event has no client application")

type Tx interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Commit(context.Context) error
	Rollback(context.Context) error
}

type DB interface {
	Begin(context.Context) (pgx.Tx, error)
}

type Projection struct{ db DB }

func NewProjection(db DB) *Projection { return &Projection{db: db} }

func (p *Projection) Execute(ctx context.Context, event *eventspb.Event) (bool, error) {
	if err := validateEnvelope(event); err != nil {
		return false, err
	}
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin bank event projection: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	applied, err := reserveEvent(ctx, tx, event)
	if err != nil || !applied {
		return false, err
	}
	switch {
	case event.GetApplicationPublicStatePublished() != nil:
		err = applyApplicationState(ctx, tx, event)
	case event.GetProductCatalogPublished() != nil:
		err = applyCatalog(ctx, tx, event)
	case event.GetLoanPublicStatePublished() != nil:
		applied, err = applyLoanState(ctx, tx, event)
	default:
		err = fmt.Errorf("unsupported bank event payload")
	}
	orphan := errors.Is(err, errOrphanApplicationEvent)
	if err != nil && !orphan {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit bank event projection: %w", err)
	}
	return applied && !orphan, nil
}

func validateEnvelope(event *eventspb.Event) error {
	if event == nil || event.GetEventId() == "" || event.GetAggregateId() == "" ||
		event.GetAggregateVersion() <= 0 || event.GetOccurredAt() == nil ||
		event.GetOccurredAt().CheckValid() != nil || strings.TrimSpace(event.GetCorrelationId()) == "" {
		return errors.New("invalid bank event envelope")
	}
	if _, err := uuid.Parse(event.GetEventId()); err != nil {
		return fmt.Errorf("invalid bank event_id: %w", err)
	}
	if event.GetApplicationPublicStatePublished() != nil {
		if event.GetAggregateType() != "APPLICATION" {
			return errors.New("application public state has invalid aggregate type")
		}
		if _, err := uuid.Parse(event.GetAggregateId()); err != nil {
			return fmt.Errorf("invalid application aggregate_id: %w", err)
		}
		return nil
	}
	if event.GetProductCatalogPublished() != nil {
		if event.GetAggregateType() != "CATALOG" || event.GetAggregateId() != "catalog" {
			return errors.New("product catalog has invalid aggregate")
		}
		return nil
	}
	if event.GetLoanPublicStatePublished() != nil {
		id, err := uuid.Parse(event.GetAggregateId())
		if (event.GetAggregateType() != "Loan" && event.GetAggregateType() != "LOAN") || err != nil || id == uuid.Nil {
			return errors.New("loan public state has invalid aggregate")
		}
		return nil
	}
	return errors.New("unsupported bank event payload")
}

func reserveEvent(ctx context.Context, tx Tx, event *eventspb.Event) (bool, error) {
	var reserved int
	err := tx.QueryRow(ctx, `
		INSERT INTO processed_events (event_id, topic, aggregate_id, aggregate_version)
		VALUES ($1, 'bank.events', $2, $3)
		ON CONFLICT DO NOTHING
		RETURNING 1`, event.GetEventId(), event.GetAggregateId(), event.GetAggregateVersion()).Scan(&reserved)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("reserve bank event: %w", err)
	}
	var storedID string
	err = tx.QueryRow(ctx, `
		SELECT event_id
		FROM processed_events
		WHERE topic = 'bank.events' AND aggregate_id = $1 AND aggregate_version = $2`,
		event.GetAggregateId(), event.GetAggregateVersion()).Scan(&storedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrEventConflict
	}
	if err != nil {
		return false, fmt.Errorf("read duplicate bank event: %w", err)
	}
	if storedID != event.GetEventId() {
		return false, ErrEventConflict
	}
	return false, nil
}

func applyApplicationState(ctx context.Context, tx Tx, event *eventspb.Event) error {
	state := event.GetApplicationPublicStatePublished()
	// Neutralize waiting projections before parsing optional payloads. Intermediate
	// terms and historical private enrichment never enter the client projection.
	if state.GetStatus() == eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION {
		state = proto.Clone(state).(*eventspb.ApplicationPublicStatePublished)
		state.ActiveOffer = nil
		state.ActiveInfoRequest = nil
		state.AssessmentJson = nil
		state.Securities = nil
		state.RequirementsPlan = nil
		state.PublicReason = ""
		state.NextAction = ""
		state.StageLabel = "Условия согласовываются"
	}
	status, err := clientStatus(state.GetStatus())
	if err != nil {
		return err
	}
	applicationID, _ := uuid.Parse(event.GetAggregateId())
	var planJSON []byte
	if plan := state.GetRequirementsPlan(); plan != nil {
		if err := validateRequirements(plan.GetItems()); err != nil {
			return err
		}
		planJSON, err = protojson.Marshal(plan)
		if err != nil {
			return err
		}
	}
	var assessmentJSON []byte
	if len(state.AssessmentJson) > 0 {
		var value assessment.PublicResult
		if len(state.AssessmentJson) > 512*1024 {
			return errors.New("public assessment too large")
		}
		if err := json.Unmarshal(state.AssessmentJson, &value); err != nil || value.SchemaVersion != 1 || value.ID == "" {
			return errors.New("invalid public assessment")
		}
		assessmentJSON, err = json.Marshal(value)
		if err != nil {
			return err
		}
	}
	securities, err := publicSecurities(state.GetSecurities())
	if err != nil {
		return err
	}
	var loanID *uuid.UUID
	if state.LoanId != nil {
		id, err := uuid.Parse(state.GetLoanId())
		if err != nil || id == uuid.Nil {
			return errors.New("invalid bank loan id")
		}
		loanID = &id
	}
	var publicReason any
	if state.GetPublicReason() != "" {
		publicReason = state.GetPublicReason()
	}
	result, err := tx.Exec(ctx, `
		UPDATE applications
		SET status = $2, stage_label = $3, next_action = $4, public_reason = $5,
		    pending_action = NULL, pending_since = NULL,
		    bank_event_version = $6, bank_requirements_plan=$7, public_assessment=$8,
		    loan_id = COALESCE($9::uuid, loan_id), securities = $10,
		    version = version + 1, updated_at = greatest(now(), updated_at)
		WHERE id = $1 AND bank_event_version < $6`,
		applicationID, status, state.GetStageLabel(), state.GetNextAction(), publicReason, event.GetAggregateVersion(), planJSON, assessmentJSON, loanID, securities)
	if err != nil {
		return fmt.Errorf("update application public state: %w", err)
	}
	if result.RowsAffected() == 0 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM applications WHERE id = $1)`, applicationID).Scan(&exists); err != nil {
			return fmt.Errorf("check projected application: %w", err)
		}
		if !exists {
			return fmt.Errorf("%w: %s", errOrphanApplicationEvent, applicationID)
		}
		return nil
	}

	if _, err := tx.Exec(ctx, `UPDATE info_requests SET is_active = false, responded_at = greatest(now(), created_at) WHERE application_id = $1 AND is_active`, applicationID); err != nil {
		return fmt.Errorf("deactivate info request: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE offers SET is_active = false WHERE application_id = $1 AND is_active`, applicationID); err != nil {
		return fmt.Errorf("deactivate offer: %w", err)
	}
	if request := state.GetActiveInfoRequest(); request != nil {
		if err := insertInfoRequest(ctx, tx, applicationID, request); err != nil {
			return err
		}
	}
	if offer := state.GetActiveOffer(); offer != nil {
		if err := insertOffer(ctx, tx, applicationID, offer); err != nil {
			return err
		}
	}
	message := state.GetStageLabel()
	if message == "" {
		message = state.GetNextAction()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO timeline_entries (id, application_id, status, action, actor_type, message, event_id, occurred_at)
		SELECT $1, $2, $3::text, 'BANK_STATE', 'SYSTEM', $4::text, $5, $6
		WHERE NOT EXISTS (
			SELECT 1 FROM (
				SELECT status, message FROM timeline_entries
				WHERE application_id = $2 AND action = 'BANK_STATE' ORDER BY occurred_at DESC, id DESC LIMIT 1
			) latest WHERE latest.status = $3::text AND latest.message = $4::text)`,
		uuid.New(), applicationID, status, message, event.GetEventId(), event.GetOccurredAt().AsTime()); err != nil {
		return fmt.Errorf("create bank state timeline: %w", err)
	}
	if err := closeCompletedAssistance(ctx, tx, applicationID, status, state.GetPublicReason(), event.GetEventId()); err != nil {
		return err
	}

	return nil
}

func applyCatalog(ctx context.Context, tx Tx, event *eventspb.Event) error {
	var latestVersion int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(aggregate_version), 0)
		FROM processed_events
		WHERE topic = 'bank.events' AND aggregate_id = 'catalog' AND event_id <> $1`, event.GetEventId()).Scan(&latestVersion); err != nil {
		return fmt.Errorf("read current catalog version: %w", err)
	}
	if latestVersion > event.GetAggregateVersion() {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM products`); err != nil {
		return fmt.Errorf("replace client product catalog: %w", err)
	}
	for _, product := range event.GetProductCatalogPublished().GetProducts() {
		if err := insertProduct(ctx, tx, product); err != nil {
			return err
		}
	}
	return nil
}

func insertProduct(ctx context.Context, tx Tx, product *commonpb.Product) error {
	if product == nil || product.GetProductId() == "" || product.GetVersion() <= 0 || product.GetCode() == "" || product.GetName() == "" ||
		product.GetMinAmount() == nil || product.GetMaxAmount() == nil || product.GetMinTermMonths() <= 0 || product.GetMaxTermMonths() < product.GetMinTermMonths() {
		return errors.New("invalid product catalog item")
	}
	id, err := uuid.Parse(product.GetProductId())
	if err != nil {
		return fmt.Errorf("invalid catalog product id: %w", err)
	}
	if err := validateMoney(product.GetMinAmount()); err != nil {
		return err
	}
	if err := validateMoney(product.GetMaxAmount()); err != nil {
		return err
	}
	tags := make([]string, 0, len(product.GetPurposeTags()))
	for _, tag := range product.GetPurposeTags() {
		switch tag {
		case commonpb.PurposeTag_PURPOSE_TAG_WORKING_CAPITAL, commonpb.PurposeTag_PURPOSE_TAG_EQUIPMENT,
			commonpb.PurposeTag_PURPOSE_TAG_EXPANSION, commonpb.PurposeTag_PURPOSE_TAG_OTHER:
			tags = append(tags, strings.TrimPrefix(tag.String(), "PURPOSE_TAG_"))
		default:
			return errors.New("invalid catalog purpose tag")
		}
	}
	documents, err := documentTypes(product.GetRequiredDocumentTypes())
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	modes, kinds, err := catalogCredit(product)
	if err != nil {
		return err
	}
	var indicativeRate any
	if product.GetIndicativeRateBps() != 0 {
		indicativeRate = product.GetIndicativeRateBps()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO products (
			id, version, code, name, description, purpose_tags,
			min_amount_kopecks, max_amount_kopecks, min_term_months,
			max_term_months, indicative_rate_bps, required_document_types, requirements_policy_version, financing_modes, security_kinds
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		id, product.GetVersion(), product.GetCode(), product.GetName(), product.GetDescription(), tags,
		product.GetMinAmount().GetAmountKopecks(), product.GetMaxAmount().GetAmountKopecks(),
		product.GetMinTermMonths(), product.GetMaxTermMonths(), indicativeRate, documents, optionalString(product.GetRequirementsPolicyVersion()), modes, kinds); err != nil {
		return fmt.Errorf("save catalog product: %w", err)
	}
	return nil
}

func insertInfoRequest(ctx context.Context, tx Tx, applicationID uuid.UUID, request *commonpb.InfoRequest) error {
	requestID, err := uuid.Parse(request.GetRequestId())
	if err != nil || requestID == uuid.Nil || request.GetCreatedAt() == nil || request.GetCreatedAt().CheckValid() != nil || strings.TrimSpace(request.GetMessage()) == "" {
		return errors.New("invalid bank info request")
	}
	fields := make([]string, 0, len(request.GetRequiredFields()))
	for _, field := range request.GetRequiredFields() {
		if field == commonpb.InfoField_INFO_FIELD_UNSPECIFIED {
			return errors.New("invalid bank info field")
		}
		fields = append(fields, strings.TrimPrefix(field.String(), "INFO_FIELD_"))
	}
	documents, err := documentTypes(request.GetRequiredDocumentTypes())
	if err != nil {
		return fmt.Errorf("bank info: %w", err)
	}
	if err := validateRequirements(request.GetRequirements()); err != nil {
		return err
	}
	if len(request.GetRequirements()) > 0 && (len(fields) > 0 || len(documents) > 0) {
		return errors.New("mixed legacy and v2 requirements")
	}
	if len(fields) == 0 && len(documents) == 0 && len(request.GetRequirements()) == 0 {
		return errors.New("bank info request is empty")
	}
	reqs := request.GetRequirements()
	if reqs == nil {
		reqs = []*commonpb.Requirement{}
	}
	reqJSON, err := json.Marshal(reqs)
	if err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `
 INSERT INTO info_requests (id, application_id, message, required_fields, required_document_types, created_at, requirements)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE
		SET message = EXCLUDED.message, required_fields = EXCLUDED.required_fields,
		    required_document_types = EXCLUDED.required_document_types, requirements=EXCLUDED.requirements,
		    created_at = EXCLUDED.created_at, is_active = true, responded_at = NULL
		WHERE info_requests.application_id = EXCLUDED.application_id`,
		requestID, applicationID, request.GetMessage(), fields, documents, request.GetCreatedAt().AsTime(), reqJSON)
	if err != nil {
		return fmt.Errorf("save bank info request: %w", err)
	}
	if result.RowsAffected() != 1 {
		return errors.New("bank info request belongs to another application")
	}
	return nil
}

func insertOffer(ctx context.Context, tx Tx, applicationID uuid.UUID, offer *commonpb.Offer) error {
	offerID, err := uuid.Parse(offer.GetOfferId())
	if err != nil || offerID == uuid.Nil || offer.GetProductId() == "" || offer.GetProductVersion() <= 0 || offer.GetAmount() == nil || offer.GetTermMonths() <= 0 || offer.GetRateBps() < 0 || offer.GetExpiresAt() == nil || offer.GetExpiresAt().CheckValid() != nil {
		return errors.New("invalid bank offer")
	}
	productID, err := uuid.Parse(offer.GetProductId())
	if err != nil || productID == uuid.Nil {
		return errors.New("invalid bank offer product id")
	}
	if err := validateMoney(offer.GetAmount()); err != nil {
		return err
	}
	var kind string
	switch offer.GetKind() {
	case commonpb.OfferKind_OFFER_KIND_OFFER:
		kind = "OFFER"
	case commonpb.OfferKind_OFFER_KIND_COUNTER_OFFER:
		kind = "COUNTER_OFFER"
	default:
		return errors.New("invalid bank offer kind")
	}
	if strings.TrimSpace(offer.GetProductName()) == "" {
		return errors.New("bank offer product name is empty")
	}
	terms, err := creditTerms(offer.GetCreditTerms())
	if err != nil {
		return err
	}
	var source any
	if p := offer.GetSourceCounteroffer(); p != nil {
		if kind != "OFFER" {
			return errors.New("counteroffer source on intermediate offer")
		}
		for _, v := range []string{p.NegotiationId, p.DecisionId} {
			id, e := uuid.Parse(v)
			if e != nil || id == uuid.Nil {
				return errors.New("invalid counteroffer source")
			}
		}
		if p.ProposalVersion < 1 {
			return errors.New("invalid counteroffer source version")
		}
		source = map[string]any{"negotiation_id": p.NegotiationId, "proposal_version": p.ProposalVersion, "decision_id": p.DecisionId}
	}
	result, err := tx.Exec(ctx, `
  INSERT INTO offers (
			id, application_id, kind, product_id, product_version, product_name,
			amount_kopecks, term_months, rate_bps, explanation, expires_at, credit_terms,source_counteroffer
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,$13)
		ON CONFLICT (id) DO UPDATE
		SET kind = EXCLUDED.kind, product_id = EXCLUDED.product_id,
		    product_version = EXCLUDED.product_version, product_name = EXCLUDED.product_name,
		    amount_kopecks = EXCLUDED.amount_kopecks, term_months = EXCLUDED.term_months,
		    rate_bps = EXCLUDED.rate_bps, explanation = EXCLUDED.explanation,
		    expires_at = EXCLUDED.expires_at, is_active = true,
		    credit_terms = COALESCE(EXCLUDED.credit_terms, offers.credit_terms),
 source_counteroffer=COALESCE(EXCLUDED.source_counteroffer,offers.source_counteroffer)
		WHERE offers.application_id = EXCLUDED.application_id
 AND (offers.source_counteroffer IS NULL OR offers.source_counteroffer IS NOT DISTINCT FROM EXCLUDED.source_counteroffer)
		  AND (offers.credit_terms IS NULL OR (
		    (offers.kind, offers.product_id, offers.product_version, offers.product_name, offers.amount_kopecks, offers.term_months, offers.rate_bps, offers.expires_at) =
		    (EXCLUDED.kind, EXCLUDED.product_id, EXCLUDED.product_version, EXCLUDED.product_name, EXCLUDED.amount_kopecks, EXCLUDED.term_months, EXCLUDED.rate_bps, EXCLUDED.expires_at)
		    AND (EXCLUDED.credit_terms IS NULL OR offers.credit_terms = EXCLUDED.credit_terms)
		  ))`,
		offerID, applicationID, kind, productID, offer.GetProductVersion(), offer.GetProductName(),
		offer.GetAmount().GetAmountKopecks(), offer.GetTermMonths(), offer.GetRateBps(), offer.GetExplanation(), offer.GetExpiresAt().AsTime(), terms, source)
	if err != nil {
		return fmt.Errorf("save bank offer: %w", err)
	}
	if result.RowsAffected() != 1 {
		return errors.New("bank offer belongs to another application or its terms changed")
	}
	return nil
}

func documentTypes(values []commonpb.DocumentType) ([]string, error) {
	documents := make([]string, 0, len(values))
	for _, value := range values {
		documentType := common.DocumentType(strings.TrimPrefix(value.String(), "DOCUMENT_TYPE_"))
		if !documentType.Valid() {
			return nil, errors.New("invalid document type")
		}
		documents = append(documents, string(documentType))
	}
	return documents, nil
}

func validateMoney(value *commonpb.Money) error {
	if value == nil || value.GetCurrency() != "RUB" || value.GetAmountKopecks() < 0 {
		return errors.New("invalid money in bank event")
	}
	return nil
}

func clientStatus(value eventspb.ClientStatus) (string, error) {
	switch value {
	case eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION:
		return "TERMS_NEGOTIATION", nil
	case eventspb.ClientStatus_CLIENT_STATUS_SUBMITTED:
		return "SUBMITTED", nil
	case eventspb.ClientStatus_CLIENT_STATUS_UNDER_REVIEW:
		return "UNDER_REVIEW", nil
	case eventspb.ClientStatus_CLIENT_STATUS_NEEDS_INFO:
		return "NEEDS_INFO", nil
	case eventspb.ClientStatus_CLIENT_STATUS_OFFER_AVAILABLE:
		return "OFFER_AVAILABLE", nil
	case eventspb.ClientStatus_CLIENT_STATUS_FORMALIZING:
		return "FORMALIZING", nil
	case eventspb.ClientStatus_CLIENT_STATUS_DISBURSED:
		return "DISBURSED", nil
	case eventspb.ClientStatus_CLIENT_STATUS_REJECTED:
		return "REJECTED", nil
	case eventspb.ClientStatus_CLIENT_STATUS_CLOSED:
		return "CLOSED", nil
	default:
		return "", errors.New("invalid client status in bank event")
	}
}

func optionalString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func validateRequirements(items []*commonpb.Requirement) error {
	seen := map[string]bool{}
	for _, r := range items {
		if r == nil || r.GetId() == "" || seen[r.GetId()] {
			return errors.New("invalid requirement id")
		}
		seen[r.GetId()] = true
		if r.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_FIELD && r.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT {
			return errors.New("invalid requirement kind")
		}
		for _, id := range r.GetDocumentIds() {
			if parsed, err := uuid.Parse(id); err != nil || parsed == uuid.Nil {
				return errors.New("invalid requirement document id")
			}
		}
	}
	return nil
}

func closeCompletedAssistance(ctx context.Context, tx Tx, id uuid.UUID, status, publicReason, eventID string) error {
	var stage string
	switch status {
	case "DISBURSED":
		stage = "APPLICATION_DISBURSED"
	case "REJECTED":
		stage = "APPLICATION_TERMINAL"
		if strings.TrimSpace(publicReason) != "" {
			stage = "APPLICATION_REJECTED"
		}
	case "CLOSED":
		stage = "APPLICATION_TERMINAL"
	default:
		return nil
	}
	key, _ := uuid.Parse(eventID)
	if err := assistance.RecordApplicationMilestone(ctx, tx, id, stage, key, nil); err != nil {
		return err
	}
	return assistance.CloseApplication(ctx, tx, id, assistanceapi.AssistanceCloseReasonAPPLICATIONTERMINAL, key)
}
