package receiverepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

const (
	statusValidation    = "VALIDATION"
	statusManualReview  = "MANUAL_REVIEW"
	statusNeedsInfo     = "NEEDS_INFO"
	statusOfferAccepted = "OFFER_ACCEPTED"
)

var (
	ErrEventConflict         = errors.New("client event ID or aggregate version conflicts with a different event")
	ErrInfoProvidedConflict  = fmt.Errorf("%w: InfoProvided does not match an open request on a NEEDS_INFO case", receive.ErrStaleEvent)
	ErrOfferResponseConflict = fmt.Errorf("%w: offer response does not match a current, unexpired offer", receive.ErrStaleEvent)
	ErrCancellationConflict  = fmt.Errorf("%w: cancellation requires a current case before signing", receive.ErrStaleEvent)
	ErrSigningConflict       = fmt.Errorf("%w: contract signing requires the accepted offer and next client event version", receive.ErrStaleEvent)
)

type Repository struct {
	db transaction.Queryer
}

func New(db transaction.Queryer) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Apply(ctx context.Context, input receive.Input) (bool, error) {
	applied, err := r.apply(ctx, input)
	if err != nil || !applied || input.Actor == nil {
		return applied, err
	}
	return applied, r.auditCommandActor(ctx, input)
}

// Both applied and skipped commands retain their authenticated actor. This
// runs in the receiving transaction, so audit failures roll back the inbox and
// all business changes and the outbox delivery can safely retry.
func (r *Repository) auditCommandActor(ctx context.Context, input receive.Input) error {
	if input.Actor == nil {
		return nil
	}
	q := transaction.QueryerFromContext(ctx, r.db)
	tag, err := q.Exec(ctx, `UPDATE audit_log SET actor_type='AGENT',actor_id=$3,details=details||jsonb_build_object('representation_id',$4::text,'assignment_id',$5::text,'grant_id',$6::text,'partner_id',$7::text)
      WHERE case_id=$1 AND details->>'event_id'=$2 AND actor_type='CLIENT'`, input.ApplicationID, input.EventID.String(), input.Actor.UserId, input.Actor.RepresentationId, input.Actor.AssignmentId, input.Actor.GrantId, input.Actor.PartnerId)
	if err != nil {
		return fmt.Errorf("audit agent command: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("agent command must have exactly one audit fact")
	}
	return nil
}

func (r *Repository) apply(ctx context.Context, input receive.Input) (bool, error) {
	if len(input.AssessmentInputJSON) == 0 {
		input.AssessmentInputJSON = []byte(`{"schema_version":1,"preferences":{}}`)
	}
	q := transaction.QueryerFromContext(ctx, r.db)
	var reserved int
	err := q.QueryRow(ctx, reserveEventQuery,
		input.EventID, input.ApplicationID, input.AggregateVersion).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		var aggregateID uuid.UUID
		var version int64
		err = q.QueryRow(ctx, selectDuplicateEventQuery, input.EventID).
			Scan(&aggregateID, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrEventConflict
		}
		if err != nil {
			return false, fmt.Errorf("read duplicate event: %w", err)
		}
		if aggregateID != input.ApplicationID || version != input.AggregateVersion {
			return false, ErrEventConflict
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reserve event: %w", err)
	}
	traceparent, tracestate := telemetry.TraceHeaders(ctx)
	if input.InfoProvided {
		return r.applyInfoWithSecurity(ctx, q, input, traceparent, tracestate)
	}
	if input.Cancelled {
		return r.applyCancellation(ctx, q, input)
	}
	if input.OfferAction == "ContractSigned" {
		applied, err := r.applyContractSigned(ctx, q, input)
		if err == nil && applied {
			_, err = q.Exec(ctx, `UPDATE cases SET pipeline_traceparent=$2,pipeline_tracestate=$3 WHERE id=$1`,
				input.ApplicationID, traceparent, tracestate)
		}
		return applied, err
	}
	if input.OfferAction != "" {
		return r.applyOfferResponse(ctx, q, input)
	}

	status := statusValidation
	var recommendation *string
	var scheduleValidation bool
	var triggeredRules []string
	var productName string
	var policyVersion *string
	markManual := func(code string) {
		status, scheduleValidation = statusManualReview, false
		manualReview := statusManualReview
		recommendation = &manualReview
		triggeredRules = []string{code}
	}
	err = q.QueryRow(ctx, selectProductQuery,
		input.ProductID, input.ProductVersion).Scan(&productName, &policyVersion)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		productName = "Неизвестный продукт"
		markManual("UNKNOWN_PRODUCT")
	case err != nil:
		return false, fmt.Errorf("load product: %w", err)
	default:
		scheduleValidation = true
		triggeredRules = []string{}
		switch {
		case policyVersion != nil && requirements.SupportedPolicy(*policyVersion):
			if input.RequirementsReferenceDate == nil || input.ProfileSchemaVersion != 2 {
				markManual("PROFILE_V2_INVALID")
			} else if _, _, conflict, mergeErr := mergeDocumentSnapshots([]byte(`[]`), input.DocumentsJSON); mergeErr != nil {
				return false, fmt.Errorf("validate submitted documents: %w", mergeErr)
			} else if conflict {
				markManual("DOCUMENT_METADATA_CONFLICT")
			}
		case policyVersion != nil:
			markManual("UNKNOWN_REQUIREMENTS_POLICY")
		case input.RequirementsReferenceDate != nil:
			markManual("PROFILE_V2_POLICY_MISMATCH")
		}
	}

	_, err = q.Exec(ctx, insertCaseQuery,
		input.ApplicationID, input.OrgID, input.ClientUserID,
		input.ProductID, input.ProductVersion, productName,
		input.CompanyINN, input.CompanyName, string(input.CompanyJSON), string(input.FormJSON),
		string(input.DocumentsJSON), input.AmountKopecks, input.TermMonths,
		input.PurposeTag, status, recommendation, triggeredRules, scheduleValidation,
		input.AggregateVersion, input.RequirementsReferenceDate, string(input.AssessmentInputJSON), traceparent, tracestate)
	if err != nil {
		return false, fmt.Errorf("create case: %w", err)
	}

	if err = settlement.CaptureApplication(ctx, q, input.ApplicationID, input.OrgID, input.PartnerAttribution, input.CompanyINN); err != nil {
		return false, err
	}

	if input.FinancingMode != "" {
		if err = checkCreditCapabilities(ctx, q, input); err != nil {
			return false, err
		}
	}
	if err = syncSecurity(ctx, q, input); err != nil {
		return false, err
	}
	_, err = q.Exec(ctx, insertAuditQuery,
		uuid.New(), input.ApplicationID, input.ClientUserID,
		reason(status, triggeredRules), input.EventID.String(), input.SubmissionChannel, input.AgentParticipation)
	if err != nil {
		return false, fmt.Errorf("audit submitted application: %w", err)
	}
	return true, nil
}

func (r *Repository) Skip(ctx context.Context, input receive.Input, reason string) error {
	q := transaction.QueryerFromContext(ctx, r.db)
	var reserved int
	err := q.QueryRow(ctx, reserveEventQuery,
		input.EventID, input.ApplicationID, input.AggregateVersion).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reserve skipped event: %w", err)
	}
	var caseVersion int64
	err = q.QueryRow(ctx, advanceSkippedClientEventQuery, input.ApplicationID, input.AggregateVersion).Scan(&caseVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("advance client event version: %w", err)
	}
	if _, err := q.Exec(ctx, insertSkippedEventAuditQuery, uuid.New(), input.ApplicationID, caseVersion,
		reason, input.EventID.String(), clientEventType(input)); err != nil {
		return fmt.Errorf("audit skipped client event: %w", err)
	}
	return r.auditCommandActor(ctx, input)
}

func clientEventType(input receive.Input) string {
	switch {
	case input.InfoProvided:
		return "InfoProvided"
	case input.Cancelled:
		return "ApplicationCancelled"
	case input.OfferAction != "":
		return input.OfferAction
	default:
		return "ApplicationSubmitted"
	}
}

func (r *Repository) applyCancellation(ctx context.Context, q transaction.Queryer, input receive.Input) (bool, error) {
	var status string
	var caseVersion, clientEventVersion int64
	var clientUserID uuid.UUID
	err := q.QueryRow(ctx, selectCaseForOfferQuery, input.ApplicationID).
		Scan(&status, &caseVersion, &clientEventVersion, &clientUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrCancellationConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock case for cancellation: %w", err)
	}
	if !cancellableStatus(status) || input.AggregateVersion != clientEventVersion+1 {
		return false, ErrCancellationConflict
	}
	var newVersion int64
	err = q.QueryRow(ctx, updateCaseForCancellationQuery, input.ApplicationID, status,
		input.AggregateVersion, caseVersion).Scan(&newVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrCancellationConflict
	}
	if err != nil {
		return false, fmt.Errorf("cancel case: %w", err)
	}
	if _, err := q.Exec(ctx, cancelOpenInfoRequestQuery, input.ApplicationID); err != nil {
		return false, fmt.Errorf("cancel open info request: %w", err)
	}
	if _, err := q.Exec(ctx, declineAvailableOfferQuery, input.ApplicationID); err != nil {
		return false, fmt.Errorf("close available offer: %w", err)
	}
	var now time.Time
	if err := q.QueryRow(ctx, selectCancellationTimeQuery).Scan(&now); err != nil {
		return false, fmt.Errorf("read cancellation time: %w", err)
	}
	if _, err := q.Exec(ctx, insertCancellationAuditQuery, uuid.New(), input.ApplicationID,
		newVersion, clientUserID, status, input.EventID, input.CancelReason, now); err != nil {
		return false, fmt.Errorf("audit cancellation: %w", err)
	}
	eventID := uuid.New()
	payload, err := publicstate.Cancelled(eventID, input.ApplicationID, newVersion, now)
	if err != nil {
		return false, fmt.Errorf("encode cancellation: %w", err)
	}
	if _, err := publicstate.Publish(ctx, q, eventID, input.ApplicationID.String(), newVersion, payload); err != nil {
		return false, fmt.Errorf("write cancellation outbox: %w", err)
	}
	return true, nil
}

func cancellableStatus(status string) bool {
	switch status {
	case "SUBMITTED", statusValidation, statusNeedsInfo, "ENRICHMENT", "SCORING",
		"DECISION", statusManualReview, "AGENT_NEGOTIATION", "OFFER", "COUNTER_OFFER", statusOfferAccepted:
		return true
	default:
		return false
	}
}

func (r *Repository) applyOfferResponse(ctx context.Context, q transaction.Queryer, input receive.Input) (bool, error) {
	if input.OfferAction != "OfferAccepted" && input.OfferAction != "OfferDeclined" {
		return false, ErrOfferResponseConflict
	}
	var status string
	var caseVersion, clientEventVersion int64
	var clientUserID uuid.UUID
	err := q.QueryRow(ctx, selectCaseForOfferQuery, input.ApplicationID).
		Scan(&status, &caseVersion, &clientEventVersion, &clientUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrOfferResponseConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock case for offer response: %w", err)
	}
	if (status != "OFFER" && status != "COUNTER_OFFER") || input.AggregateVersion != clientEventVersion+1 {
		return false, ErrOfferResponseConflict
	}
	var offerID uuid.UUID
	var expiresAt, now time.Time
	err = q.QueryRow(ctx, selectCurrentOfferQuery, input.ApplicationID).Scan(&offerID, &expiresAt, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrOfferResponseConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock current offer: %w", err)
	}
	if offerID != input.OfferID {
		return false, ErrOfferResponseConflict
	}

	newStatus, offerStatus := statusOfferAccepted, "ACCEPTED"
	auditAction, publicAction := input.OfferAction, input.OfferAction
	if input.OfferAction == "OfferDeclined" {
		newStatus, offerStatus = "CANCELLED", "DECLINED"
	}
	updateQuery := updateOfferResponseQuery
	if !expiresAt.After(now) {
		newStatus, offerStatus = "EXPIRED", "EXPIRED"
		auditAction, publicAction = "OFFER_RESPONSE_EXPIRED", "OfferExpired"
		updateQuery = expireOfferResponseQuery
	}
	result, err := q.Exec(ctx, updateQuery, input.OfferID, input.ApplicationID, offerStatus, now)
	if err != nil {
		return false, fmt.Errorf("update offer response: %w", err)
	}
	if result.RowsAffected() != 1 {
		return false, ErrOfferResponseConflict
	}
	var newVersion int64
	err = q.QueryRow(ctx, updateCaseForOfferQuery, input.ApplicationID, status, newStatus,
		input.AggregateVersion, caseVersion, now).Scan(&newVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrOfferResponseConflict
	}
	if err != nil {
		return false, fmt.Errorf("update case for offer response: %w", err)
	}
	_, err = q.Exec(ctx, insertOfferResponseAuditQuery, uuid.New(), input.ApplicationID, newVersion,
		auditAction, clientUserID, status, newStatus, input.EventID, input.OfferID, now)
	if err != nil {
		return false, fmt.Errorf("audit offer response: %w", err)
	}
	eventID := uuid.New()
	payload, err := publicstate.OfferResponse(eventID, input.ApplicationID, newVersion, now, publicAction)
	if err != nil {
		return false, fmt.Errorf("encode offer response: %w", err)
	}
	_, err = publicstate.Publish(ctx, q, eventID, input.ApplicationID.String(), newVersion, payload)
	if err != nil {
		return false, fmt.Errorf("write offer response outbox: %w", err)
	}
	return true, nil
}

func (r *Repository) applyInfoProvided(ctx context.Context, q transaction.Queryer, input receive.Input) (bool, error) {
	var status string
	var clientEventVersion int64
	var companyINN string
	var storedDocuments []byte
	var referenceDate *time.Time
	var productID uuid.UUID
	var productVersion int64
	err := q.QueryRow(ctx, selectCaseForInfoQuery, input.ApplicationID).Scan(
		&status, &clientEventVersion, &companyINN, &storedDocuments,
		&referenceDate, &productID, &productVersion,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrInfoProvidedConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock case for InfoProvided: %w", err)
	}
	if status != statusNeedsInfo || input.AggregateVersion <= clientEventVersion {
		return false, ErrInfoProvidedConflict
	}
	var requestID uuid.UUID
	var requestJSON []byte
	err = q.QueryRow(ctx, selectOpenInfoRequestQuery, input.ApplicationID).Scan(&requestID, &requestJSON)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && requestID != input.RequestID) {
		return false, ErrInfoProvidedConflict
	}
	if err != nil {
		return false, fmt.Errorf("lock open info request: %w", err)
	}
	if referenceDate != nil && string(requestJSON) != "[]" {
		return r.applyV2InfoProvided(ctx, q, input, companyINN, storedDocuments,
			*referenceDate, productID, productVersion, requestJSON)
	}
	if input.InvalidDocumentMetadata {
		return false, receive.ErrInvalidEvent
	}
	result, err := q.Exec(ctx, fulfillInfoRequestQuery, input.RequestID, input.ApplicationID)
	if err != nil {
		return false, fmt.Errorf("fulfill info request: %w", err)
	}
	if result.RowsAffected() != 1 {
		return false, ErrInfoProvidedConflict
	}
	var version int64
	err = q.QueryRow(ctx, updateCaseFromInfoQuery,
		input.ApplicationID, input.CompanyINN, input.CompanyName,
		string(input.CompanyJSON), string(input.FormJSON), string(input.DocumentsJSON),
		input.AmountKopecks, input.TermMonths, input.PurposeTag, input.AggregateVersion, input.RequestID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrInfoProvidedConflict
	}
	if err != nil {
		return false, fmt.Errorf("update case from InfoProvided: %w", err)
	}
	_, err = q.Exec(ctx, insertInfoProvidedAuditQuery, uuid.New(), input.ApplicationID, version,
		input.EventID.String(), input.RequestID.String(), input.AgentParticipation)
	if err != nil {
		return false, fmt.Errorf("audit InfoProvided: %w", err)
	}
	return true, nil
}

func reason(status string, triggeredRules []string) string {
	if status == statusManualReview && len(triggeredRules) > 0 {
		return triggeredRules[0]
	}
	return ""
}

func (r *Repository) applyInfoWithSecurity(ctx context.Context, q transaction.Queryer, input receive.Input, traceparent, tracestate string) (bool, error) {
	var err error

	var lockedID uuid.UUID
	if err = q.QueryRow(ctx, "SELECT id,product_id,product_version FROM cases WHERE id=$1 FOR UPDATE", input.ApplicationID).Scan(&lockedID, &input.ProductID, &input.ProductVersion); err != nil {
		return false, err
	}
	if input.FinancingMode != "" {
		if err = checkCreditCapabilities(ctx, q, input); err != nil {
			return false, err
		}
	}
	if err = syncSecurity(ctx, q, input); err != nil {
		return false, err
	}
	applied, err := r.applyInfoProvided(ctx, q, input)
	if err == nil && applied {
		_, err = q.Exec(ctx, `UPDATE cases SET assessment_input=$2::jsonb,pipeline_traceparent=$3,pipeline_tracestate=$4
			    WHERE id=$1`, input.ApplicationID, string(input.AssessmentInputJSON), traceparent, tracestate)
	}
	return applied, err
}
