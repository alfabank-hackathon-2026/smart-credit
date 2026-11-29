package counteroffer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	assessmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
)

func (r *Repository) Handle(ctx context.Context, e *pb.PartnerEvent) error {
	return r.tx.WithinTransaction(ctx, func(ctx context.Context) error { return Apply(ctx, transaction.QueryerFromContext(ctx, r.db), e) })
}

func Apply(ctx context.Context, q transaction.Queryer, e *pb.PartnerEvent) error {
	return ApplyAt(ctx, q, e, time.Time{})
}

// ApplyAt uses a bank clock and requires the caller's transaction. Client access
// has already been authorized at command commit; route projections never reauthorize it.
func ApplyAt(ctx context.Context, q transaction.Queryer, e *pb.PartnerEvent, now time.Time) error {
	useDatabaseClock := now.IsZero()
	topic := ""
	switch e.GetPayload().(type) {
	case *pb.PartnerEvent_CounterofferRouted:
		topic = RouteTopic
	case *pb.PartnerEvent_CounterofferDecisionAuthorized:
		topic = DecisionTopic
	default:
		return nil
	}
	app, err := uuid.Parse(e.GetAggregateId())
	if err != nil || app == uuid.Nil || !validID(e.GetEventId()) || e.GetAggregateVersion() < 1 {
		return ErrInvalid
	}
	var state string
	var caseVersion int64
	if err = q.QueryRow(ctx, `SELECT status,version FROM cases WHERE id=$1 FOR UPDATE`, app).Scan(&state, &caseVersion); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if useDatabaseClock {
		if err = q.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	var old []byte
	err = q.QueryRow(ctx, "SELECT payload_hash FROM bank_counteroffer_inbox WHERE event_id=$1", e.EventId).Scan(&old)
	if err == nil {
		if !bytes.Equal(old, hash[:]) {
			return ErrIdempotency
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Transport identity is independent from proposal and review versions. Different
	// commands are not dropped just because a later command was delivered first.
	var existing string
	err = q.QueryRow(ctx, `SELECT event_id::text FROM bank_counteroffer_inbox WHERE application_id=$1 AND topic=$2 AND aggregate_version=$3`, app, topic, e.AggregateVersion).Scan(&existing)
	if err == nil {
		return ErrIdempotency
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	v, err := Load(ctx, q, app)
	if err != nil {
		return err
	}
	switch p := e.GetPayload().(type) {
	case *pb.PartnerEvent_CounterofferRouted:
		if err = applyRoute(ctx, q, app, v, p.CounterofferRouted); err != nil {
			return err
		}
	case *pb.PartnerEvent_CounterofferDecisionAuthorized:
		if err = applyAuthorized(ctx, q, app, v, p.CounterofferDecisionAuthorized, state, caseVersion, now, useDatabaseClock); err != nil {
			return err
		}
	}
	_, err = q.Exec(ctx, `INSERT INTO bank_counteroffer_inbox(event_id,application_id,topic,aggregate_version,payload_hash) VALUES($1,$2,$3,$4,$5)`, e.EventId, app, topic, e.AggregateVersion, hash[:])
	return err
}

func applyRoute(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview, body *pb.CounterofferRouted) error {
	var err error
	if body == nil || !identity(v, body.ApplicationId, body.CaseId, body.PartnerId) || !validRoute(body.Route) {
		return ErrInvalid
	}
	// Full route snapshots may skip old transport versions. Financial input is ignored.
	var receivedRoute bool
	if err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bank_counteroffer_inbox WHERE application_id=$1 AND topic=$2)`, app, RouteTopic).Scan(&receivedRoute); err != nil {
		return err
	}
	if !receivedRoute || body.Route.Version > v.Route.GetVersion() {
		v.Route = proto.Clone(body.Route).(*pb.CounterofferRoute)
		if err = Save(ctx, q, app, v); err != nil {
			return err
		}
	}
	if body.Route.Version == v.Route.GetVersion() && !proto.Equal(body.Route, v.Route) {
		return ErrIdempotency
	}
	return nil
}

func applyAuthorized(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview, body *pb.CounterofferDecisionAuthorized, state string, caseVersion int64, now time.Time, useDatabaseClock bool) error {
	var err error
	var old []byte
	if !validCommand(v, body) {
		return ErrInvalid
	}
	command, marshalErr := proto.MarshalOptions{Deterministic: true}.Marshal(body)
	if marshalErr != nil {
		return marshalErr
	}
	commandHash := sha256.Sum256(command)
	err = q.QueryRow(ctx, "SELECT command_hash FROM bank_counteroffer_commands WHERE decision_id=$1", body.Decision.DecisionId).Scan(&old)
	if err == nil {
		if !bytes.Equal(old, commandHash[:]) {
			return ErrIdempotency
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	d := proto.Clone(body.Decision).(*pb.CounterofferDecision)
	now, err = resolveAuthorized(ctx, q, app, v, body, state, caseVersion, now, useDatabaseClock, d)
	if err != nil {
		return err
	}
	v.Version++
	v.Decisions = append(v.Decisions, d)
	result, marshalErr := proto.Marshal(d)
	if marshalErr != nil {
		return marshalErr
	}
	if _, err = q.Exec(ctx, `INSERT INTO bank_counteroffer_commands(decision_id,application_id,command_hash,command,result) VALUES($1,$2,$3,$4,$5)`, d.DecisionId, app, commandHash[:], command, result); err != nil {
		return err
	}
	if err = Save(ctx, q, app, v); err != nil {
		return err
	}
	if err = Publish(ctx, q, app, v); err != nil {
		return err
	}
	if err = auditAgentDecision(ctx, q, app, caseVersion, body, d, now); err != nil {
		return err
	}
	return nil
}

func resolveAuthorized(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview, body *pb.CounterofferDecisionAuthorized, state string, caseVersion int64, now time.Time, useDatabaseClock bool, d *pb.CounterofferDecision) (time.Time, error) {
	var err error
	d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_STATE_CONFLICT
	current := v.Current
	switch {
	case d.NegotiationId != current.NegotiationId || d.ProposalVersion != current.ProposalVersion:
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_STALE_VERSION
	case current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED:
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_EXPIRED
	case state != "AGENT_NEGOTIATION" || current.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT:
		// terminal STATE_CONFLICT, recorded below
	case !now.Before(current.ExpiresAt.AsTime()):
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_EXPIRED
		setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED)
	case proposalStale(v):
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE
	case body.ExpectedReviewVersion != v.Version:
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_STALE_VERSION
	case d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_DECLINE:
		if _, err = q.Exec(ctx, `UPDATE offers SET status='DECLINED' WHERE case_id=$1 AND status='NEGOTIATION'`, app); err != nil {
			return now, err
		}
		if _, err = q.Exec(ctx, `UPDATE cases SET status='CANCELLED',version=version+1,audit_version=audit_version+1,updated_at=$2 WHERE id=$1`, app, now); err != nil {
			return now, err
		}
		eventID := uuid.New()
		payload, encodeErr := publicstate.OfferResponse(eventID, app, caseVersion+1, now, "OfferDeclined")
		if encodeErr != nil {
			return now, encodeErr
		}
		if _, err = publicstate.Publish(ctx, q, eventID, app.String(), caseVersion+1, payload); err != nil {
			return now, err
		}
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED
		setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_DECLINED)
	case d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES:
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED
		setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_CHANGES_REQUESTED)
	default:
		currentTerms, checkErr := termsCurrent(ctx, q, app, v, now)
		if checkErr != nil {
			return now, checkErr
		}
		if !currentTerms {
			d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE
			break
		}
		if useDatabaseClock {
			if err = q.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
				return now, err
			}
		}
		if !now.Before(current.ExpiresAt.AsTime()) {
			d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_EXPIRED
			setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED)
			break
		}
		final, releaseErr := release(ctx, q, app, v, caseVersion, d.DecisionId, now)
		if releaseErr != nil {
			return now, releaseErr
		}
		d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED
		d.FinalOfferId = &final
		setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED)
		v.Current.FinalOfferId = &final
		for _, rev := range v.Revisions {
			if rev.ProposalVersion == v.Current.ProposalVersion {
				rev.FinalOfferId = &final
			}
		}
	}
	return now, nil
}

func validID(s string) bool { id, err := uuid.Parse(s); return err == nil && id != uuid.Nil }
func identity(v *pb.CounterofferReview, app, c, p string) bool {
	return v.Current != nil && app == v.Current.ApplicationId && c == v.Current.CaseId && p == v.Current.PartnerId
}

func validRoute(r *pb.CounterofferRoute) bool {
	if r == nil || r.Version < 1 || r.CheckedAt == nil || r.CheckedAt.CheckValid() != nil {
		return false
	}
	switch r.Recipient {
	case pb.CounterofferRoute_PENDING:
		return r.AssignedAgentId == nil && r.BlockReason == pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_UNSPECIFIED
	case pb.CounterofferRoute_ASSIGNED_AGENT:
		return validID(r.GetAssignedAgentId()) && r.BlockReason == pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_UNSPECIFIED
	case pb.CounterofferRoute_BLOCKED:
		return r.BlockReason >= pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_NO_ASSIGNEE && r.BlockReason <= pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_ACCESS_CHECK_UNAVAILABLE
	}
	return false
}

func validCommand(v *pb.CounterofferReview, b *pb.CounterofferDecisionAuthorized) bool {
	if b == nil || !identity(v, b.ApplicationId, b.CaseId, b.PartnerId) || !validID(b.AssignmentId) || !validID(b.GrantId) || b.GrantVersion < 1 || b.AccessRevision < 0 || b.ExpectedReviewVersion < 1 {
		return false
	}
	d := b.Decision
	if d == nil || !validID(d.DecisionId) || !validID(d.AgentId) || !validID(d.NegotiationId) || d.ProposalVersion < 1 || d.DecidedAt == nil || d.DecidedAt.CheckValid() != nil || d.FinalOfferId != nil || d.Result != pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING {
		return false
	}
	if strings.ContainsRune(d.GetComment(), '\x00') || utf8.RuneCountInString(d.GetComment()) > 1000 || d.Comment != nil && utf8.RuneCountInString(d.GetComment()) < 1 {
		return false
	}
	return d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE || d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_DECLINE || (d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES && strings.TrimSpace(d.GetComment()) != "")
}

func proposalStale(v *pb.CounterofferReview) bool {
	for _, d := range v.Decisions {
		if d.ProposalVersion == v.Current.ProposalVersion && d.NegotiationId == v.Current.NegotiationId && d.Result == pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE {
			return true
		}
	}
	return false
}

func setStatus(v *pb.CounterofferReview, s pb.CounterofferStatus) {
	v.Current.Status = s
	for _, rev := range v.Revisions {
		if rev.ProposalVersion == v.Current.ProposalVersion {
			rev.Status = s
		}
	}
}

func termsCurrent(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview, now time.Time) (bool, error) {
	var current bool
	if err := q.QueryRow(ctx, `SELECT r.assessment_generation=c.assessment_generation AND r.input_revision=c.scoring_input_revision AND o.status='NEGOTIATION' FROM bank_counteroffer_revisions r JOIN offers o ON o.id=r.bank_offer_id JOIN cases c ON c.id=$1 WHERE r.negotiation_id=$2 AND r.proposal_version=$3`, app, v.Current.NegotiationId, v.Current.ProposalVersion).Scan(&current); err != nil {
		return false, err
	}
	if !current {
		return false, nil
	}
	t := v.Current.ProposedTerms
	// Distinguish transient SQL failures from terminal banking revalidation failures.
	version, err := assessmentrepository.CheckCurrentOffer(ctx, q, app, uuid.MustParse(t.ProductId), creditcalc.Terms{AmountKopecks: t.Amount.AmountKopecks, TermMonths: int(t.TermMonths), RateBPS: int(t.RateBps)}, now)
	if err != nil {
		if err.Error() == "ASSESSMENT_REQUIRED" || err.Error() == "ASSESSMENT_STALE" || err.Error() == "CANDIDATE_NOT_FOUND" {
			return false, nil
		}
		// Financial rule failures also mean a new bank version is required; database
		// and context errors must retry without committing an inbox receipt.
		if strings.HasPrefix(err.Error(), "ASSESSMENT_") || strings.HasPrefix(err.Error(), "OFFER_") || strings.HasPrefix(err.Error(), "BASE_") || strings.HasPrefix(err.Error(), "STRESS_") || bankingRule(err.Error()) {
			return false, nil
		}
		return false, err
	}
	if version != t.ProductVersion {
		return false, nil
	}
	schedule := t.GetCreditTerms().GetPaymentSchedule()
	return len(schedule) > 0 && schedule[0].DueDate > now.UTC().Format(time.DateOnly), nil
}

func bankingRule(code string) bool {
	switch code {
	case "ADMISSION_NOT_CLEAR", "FINANCIALS_INSUFFICIENT", "RISK_NOT_ELIGIBLE", "LINE_SCHEDULE_UNDEFINED", "PRODUCT_UNAVAILABLE", "PRODUCT_RANGE", "BELOW_USEFUL_AMOUNT", "PREFERRED_TERM_EXCEEDED", "RATE_NOT_ALLOWED", "PREFERRED_PAYMENT_EXCEEDED":
		return true
	}
	return false
}

func release(ctx context.Context, q transaction.Queryer, app uuid.UUID, v *pb.CounterofferReview, caseVersion int64, decision string, now time.Time) (string, error) {
	current := v.Current
	t := current.ProposedTerms
	final := uuid.NewString()
	tag, err := q.Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,product_name,amount_kopecks,term_months,rate_bps,explanation,expires_at,credit_terms,source_negotiation_id,source_proposal_version,source_decision_id)
 SELECT $1,o.case_id,o.decision_id,'OFFER',o.product_id,o.product_version,o.product_name,o.amount_kopecks,o.term_months,o.rate_bps,o.explanation,o.expires_at,o.credit_terms,$2,$3,$5
 FROM offers o JOIN bank_counteroffer_revisions r ON r.bank_offer_id=o.id
 WHERE r.negotiation_id=$2 AND r.proposal_version=$3 AND o.case_id=$4 AND o.status='NEGOTIATION'`, final, current.NegotiationId, current.ProposalVersion, app, decision)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", ErrState
	}
	if _, err = q.Exec(ctx, `UPDATE cases SET status='OFFER',recommendation='APPROVE',public_reason=$2,version=version+1,audit_version=audit_version+1,updated_at=$3 WHERE id=$1`, app, current.BankExplanation, now); err != nil {
		return "", err
	}
	var explanation string
	if err = q.QueryRow(ctx, "SELECT explanation FROM offers WHERE id=$1", final).Scan(&explanation); err != nil {
		return "", err
	}
	offer := &commonpb.Offer{OfferId: final, Kind: commonpb.OfferKind_OFFER_KIND_OFFER, ProductId: t.ProductId, ProductVersion: t.ProductVersion, ProductName: t.ProductName, Amount: t.Amount, TermMonths: t.TermMonths, RateBps: t.RateBps, ExpiresAt: current.ExpiresAt, Explanation: explanation, CreditTerms: t.CreditTerms, SourceCounteroffer: &commonpb.CounterofferSource{NegotiationId: current.NegotiationId, ProposalVersion: current.ProposalVersion, DecisionId: decision}}
	eventID := uuid.New()
	payload, err := publicstate.Decision(eventID, app, caseVersion+1, now, "APPROVE", current.BankExplanation, offer, nil)
	if err != nil {
		return "", err
	}
	_, err = publicstate.Publish(ctx, q, eventID, app.String(), caseVersion+1, payload)
	return final, err
}

// An authorized decision is an agent command, even when the bank records a
// stale or conflicting result. Keep the command identity with the audit fact.
func auditAgentDecision(ctx context.Context, q transaction.Queryer, app uuid.UUID, version int64, command *pb.CounterofferDecisionAuthorized, decision *pb.CounterofferDecision, now time.Time) error {
	details, err := json.Marshal(map[string]any{
		"decision_id": decision.DecisionId, "assignment_id": command.AssignmentId,
		"grant_id": command.GrantId, "grant_version": command.GrantVersion,
		"partner_id": command.PartnerId, "access_revision": command.AccessRevision,
		"action": decision.Action.String(), "result": decision.Result.String(),
	})
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,actor_id,details,occurred_at) VALUES($1,$2,$3,'COUNTEROFFER_DECISION','AGENT',$4,$5,$6)`, uuid.New(), app, version, decision.AgentId, details, now)
	return err
}

func audit(ctx context.Context, q transaction.Queryer, app uuid.UUID, version int64, action, decision string, now time.Time) error {
	details, _ := json.Marshal(map[string]string{"decision_id": decision})
	_, err := q.Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,details,occurred_at) VALUES($1,$2,$3,$4,'SYSTEM',$5,$6)`, uuid.New(), app, version, action, details, now)
	return err
}

// ExpireOnce keeps the application open and marks only its intermediate version.
func (r *Repository) ExpireOnce(ctx context.Context) (bool, error) {
	var changed bool
	err := r.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		changed, err = ExpireOne(ctx, transaction.QueryerFromContext(ctx, r.db), time.Now().UTC())
		return err
	})
	return changed && err == nil, err
}

func ExpireOne(ctx context.Context, q transaction.Queryer, now time.Time) (bool, error) {
	var app uuid.UUID
	var raw []byte
	var version int64
	err := q.QueryRow(ctx, `SELECT c.id,r.snapshot,c.version FROM bank_counteroffer_reviews r JOIN cases c ON c.id=r.application_id
 WHERE c.status='AGENT_NEGOTIATION' AND EXISTS(SELECT 1 FROM offers o WHERE o.case_id=c.id AND o.status='NEGOTIATION' AND o.expires_at<=$1)
 ORDER BY c.id FOR UPDATE OF c SKIP LOCKED LIMIT 1`, now).Scan(&app, &raw, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v, err := Load(ctx, q, app)
	if err != nil {
		return false, err
	}
	if v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED {
		return false, nil
	}
	if now.Before(v.Current.ExpiresAt.AsTime()) {
		// Old superseded offers can expire without touching the current version.
		_, err = q.Exec(ctx, `UPDATE offers SET status='EXPIRED' WHERE case_id=$1 AND status='NEGOTIATION' AND expires_at<=$2`, app, now)
		return true, err
	}
	if _, err = q.Exec(ctx, `UPDATE offers SET status='EXPIRED' WHERE case_id=$1 AND status='NEGOTIATION' AND expires_at<=$2`, app, now); err != nil {
		return false, err
	}
	if v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED {
		return true, nil
	}
	setStatus(v, pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED)
	v.Version++
	if err = Save(ctx, q, app, v); err != nil {
		return false, err
	}
	if err = Publish(ctx, q, app, v); err != nil {
		return false, err
	}
	return true, audit(ctx, q, app, version, "COUNTEROFFER_EXPIRED", "", now)
}
