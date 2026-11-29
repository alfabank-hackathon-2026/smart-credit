package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	gen "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/counteroffer"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
)

const (
	ReviewBank     = "partner.counteroffer.bank"
	ReviewAgent    = "partner.counteroffer.agent"
	reviewRoute    = "partner.counteroffer.client"
	reviewDecision = "partner.counteroffer.decisions"
)

var (
	reviewUnavailable = problem{503, "COUNTEROFFER_ACCESS_UNAVAILABLE"}
	reviewRevoked     = problem{403, "COUNTEROFFER_ACCESS_REVOKED"}
	reviewVersion     = problem{409, "COUNTEROFFER_VERSION_CONFLICT"}
	reviewState       = problem{409, "COUNTEROFFER_STATE_CONFLICT"}
	reviewKey         = problem{409, "IDEMPOTENCY_CONFLICT"}
)

func (s *Service) WithCounteroffer(verifier *partneridentity.Verifier, signer *partneridentity.Signer) *Service {
	s.reviewVerifier, s.reviewSigner = verifier, signer
	s.reviewRoutes = gen.Handler(s)
	return s
}

func reviewPath(path string) bool {
	return strings.HasPrefix(path, "/internal/client/partner-cases/") && strings.Contains(path, "/counteroffer-review/")
}

// No network operation is permitted in this function or its command callers.
// Application -> link -> assistance -> grant is the command lock order. Closing
// assistance or revoking a grant conflicts with the SHARE locks until commit.
func reviewAccess(ctx context.Context, tx pgx.Tx, caseID uuid.UUID) (api.CounterofferAccess, error) {
	var a api.CounterofferAccess
	var org, help uuid.UUID
	var state string
	var pending *string
	err := tx.QueryRow(ctx, `SELECT a.id,a.org_id,a.status,a.pending_action FROM applications a JOIN partner_applications p ON p.application_id=a.id WHERE p.case_id=$1 FOR UPDATE OF a`, caseID).Scan(&a.ApplicationId, &org, &state, &pending)
	if err != nil {
		return a, err
	}
	err = tx.QueryRow(ctx, `SELECT case_id,partner_id,assistance_id,access_revision FROM partner_applications WHERE application_id=$1 AND org_id=$2 FOR UPDATE`, a.ApplicationId, org).Scan(&a.CaseId, &a.PartnerId, &help, &a.AccessRevision)
	if err != nil {
		return a, err
	}
	var open bool
	var need uuid.UUID
	var app *uuid.UUID
	err = tx.QueryRow(ctx, `SELECT closed_at IS NULL,need_id,application_id FROM client_assistances WHERE id=$1 AND org_id=$2 FOR SHARE`, help, org).Scan(&open, &need, &app)
	if err != nil {
		return a, err
	}
	reason := api.CounterofferBlockReason("GRANT_REVOKED")
	a.BlockReason = &reason
	if open && app != nil && *app == a.ApplicationId && state != "CLOSED" && state != "REJECTED" && state != "DISBURSED" && (pending == nil || *pending != "CANCEL_PENDING") {
		var grant, assignment, agent uuid.UUID
		var version int64
		err = tx.QueryRow(ctx, `SELECT id,assignment_id,agent_id,version FROM client_assistance_grants WHERE assistance_id=$1 AND org_id=$2 AND need_id=$3 AND application_id=$4 AND revoked_at IS NULL FOR SHARE`, help, org, need, a.ApplicationId).Scan(&grant, &assignment, &agent, &version)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return a, err
		}
		if err == nil {
			a.Active = true
			a.BlockReason = nil
			a.GrantId = &grant
			a.AssignmentId = &assignment
			a.AssignedAgentId = &agent
			a.GrantVersion = &version
		}
	}
	err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&a.CheckedAt)
	return a, err
}

func (s *Service) GetCounterofferGrantAccess(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	var a api.CounterofferAccess
	err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error { var err error; a, err = reviewAccess(r.Context(), tx, id); return err })
	if err != nil {
		fail(w, r, err)
		return
	}
	result(w, a)
}

func validReviewInput(in api.InternalCounterofferDecision) bool {
	d, i := in.Decision, in.Identity
	if d.NegotiationId == uuid.Nil || d.ProposalVersion < 1 || i.AgentId == uuid.Nil || i.PartnerId == uuid.Nil || i.AssignmentId == uuid.Nil || i.GrantId == uuid.Nil || i.GrantVersion < 1 || i.AccessRevision < 0 {
		return false
	}
	if d.Comment != nil && (!utf8.ValidString(*d.Comment) || utf8.RuneCountInString(*d.Comment) < 1 || utf8.RuneCountInString(*d.Comment) > 1000 || strings.ContainsRune(*d.Comment, 0)) {
		return false
	}
	return d.Action == "APPROVE" || d.Action == "DECLINE" || d.Action == "REQUEST_CHANGES" && d.Comment != nil && strings.TrimSpace(*d.Comment) != ""
}

func matchesReviewIdentity(a api.CounterofferAccess, i api.CounterofferAgentIdentity) error {
	if a.PartnerId != i.PartnerId {
		return missing
	}
	if !a.Active {
		return reviewRevoked
	}
	if *a.AssignedAgentId != i.AgentId || *a.AssignmentId != i.AssignmentId {
		return missing
	}
	if *a.GrantId != i.GrantId || *a.GrantVersion != i.GrantVersion || a.AccessRevision != i.AccessRevision {
		return reviewRevoked
	}
	return nil
}

func (s *Service) AuthorizeCounterofferDecision(w http.ResponseWriter, r *http.Request, id uuid.UUID, p gen.AuthorizeCounterofferDecisionParams) {
	var in api.InternalCounterofferDecision
	expected, err := etag.ParseIfMatch(p.IfMatch)
	if err != nil || expected < 1 || p.IdempotencyKey == uuid.Nil || readJSON(r, &in) != nil || !validReviewInput(in) {
		fail(w, r, invalid)
		return
	}
	var receipt *pb.CounterofferDecision
	err = pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		var err error
		receipt, err = authorizeReview(r.Context(), tx, id, p.IdempotencyKey, p.IfMatch, expected, in)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(reviewReceipt(receipt))
}

func authorizeReview(ctx context.Context, tx pgx.Tx, id, key uuid.UUID, match string, expected int64, in api.InternalCounterofferDecision) (*pb.CounterofferDecision, error) {
	a, err := reviewAccess(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err = matchesReviewIdentity(a, in.Identity); err != nil {
		return nil, err
	}
	var help, org uuid.UUID
	if err = tx.QueryRow(ctx, `SELECT assistance_id,org_id FROM partner_applications WHERE application_id=$1`, a.ApplicationId).Scan(&help, &org); err != nil {
		return nil, err
	}
	if err = LockAssistanceRepresentation(ctx, tx, org, help, a.PartnerId); err != nil {
		return nil, err
	}
	raw, err := json.Marshal([]any{match, in})
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	var hash, body []byte
	err = tx.QueryRow(ctx, `SELECT request_hash,receipt FROM client_counteroffer_commands WHERE case_id=$1 AND actor_id=$2 AND idempotency_key=$3`, id, in.Identity.AgentId, key).Scan(&hash, &body)
	if err == nil {
		if !bytes.Equal(hash, digest[:]) {
			return nil, reviewKey
		}
		d := new(pb.CounterofferDecision)
		err = proto.Unmarshal(body, d)
		return d, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	// Replay precedes all bank version/expiry checks so a lost commit response can
	// still be recovered after the bank result or a newer proposal has arrived.
	v, err := loadReview(ctx, tx, a.ApplicationId)
	if err != nil {
		return nil, err
	}
	d := in.Decision
	if v == nil {
		return nil, reviewUnavailable
	}
	if v.Version != expected || v.Current.NegotiationId != d.NegotiationId.String() || v.Current.ProposalVersion != d.ProposalVersion {
		return nil, reviewVersion
	}
	if !a.CheckedAt.Before(v.Current.ExpiresAt.AsTime()) || v.Current.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED {
		return nil, problem{410, "COUNTEROFFER_EXPIRED"}
	}
	if v.Current.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT || staleReview(v) {
		return nil, reviewState
	}
	var allowed bool
	if err = tx.QueryRow(ctx, `SELECT status IN ('TERMS_NEGOTIATION','UNDER_REVIEW','SUBMITTED','NEEDS_INFO') AND pending_action IS NULL FROM applications WHERE id=$1`, a.ApplicationId).Scan(&allowed); err != nil {
		return nil, err
	}
	if !allowed {
		return nil, reviewState
	}
	action := pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE
	if d.Action == "DECLINE" {
		action = pb.CounterofferAction_COUNTEROFFER_ACTION_DECLINE
	}
	if d.Action == "REQUEST_CHANGES" {
		action = pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES
	}
	receipt := &pb.CounterofferDecision{DecisionId: uuid.NewString(), NegotiationId: d.NegotiationId.String(), ProposalVersion: d.ProposalVersion, AgentId: in.Identity.AgentId.String(), Action: action, Comment: d.Comment, DecidedAt: timestamppb.New(a.CheckedAt), Result: pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING}
	body, err = proto.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO client_counteroffer_commands(case_id,actor_id,idempotency_key,request_hash,decision_id,receipt) VALUES($1,$2,$3,$4,$5,$6)`, id, in.Identity.AgentId, key, digest[:], receipt.DecisionId, body)
	if err != nil {
		return nil, err
	}
	command := &pb.CounterofferDecisionAuthorized{ApplicationId: a.ApplicationId.String(), CaseId: id.String(), PartnerId: a.PartnerId.String(), AssignmentId: in.Identity.AssignmentId.String(), GrantId: in.Identity.GrantId.String(), GrantVersion: in.Identity.GrantVersion, AccessRevision: in.Identity.AccessRevision, ExpectedReviewVersion: expected, Decision: receipt}
	err = partnerstream.Enqueue(ctx, tx, reviewDecision, &pb.PartnerEvent{AggregateId: a.ApplicationId.String(), Payload: &pb.PartnerEvent_CounterofferDecisionAuthorized{CounterofferDecisionAuthorized: command}})
	return receipt, err
}

func reviewReceipt(d *pb.CounterofferDecision) api.CounterofferDecision {
	out := api.CounterofferDecision{DecisionId: uuid.MustParse(d.DecisionId), NegotiationId: uuid.MustParse(d.NegotiationId), ProposalVersion: d.ProposalVersion, AgentId: uuid.MustParse(d.AgentId), Action: api.CounterofferAction(strings.TrimPrefix(d.Action.String(), "COUNTEROFFER_ACTION_")), Comment: d.Comment, DecidedAt: d.DecidedAt.AsTime(), Result: api.CounterofferDecisionResult(strings.TrimPrefix(d.Result.String(), "COUNTEROFFER_DECISION_RESULT_"))}
	if d.FinalOfferId != nil {
		id := uuid.MustParse(*d.FinalOfferId)
		out.FinalOfferId = &id
	}
	return out
}

func loadReview(ctx context.Context, tx pgx.Tx, app uuid.UUID) (*pb.CounterofferReview, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT snapshot FROM client_counteroffer_reviews WHERE application_id=$1`, app).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(raw) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := new(pb.CounterofferReview)
	err = proto.Unmarshal(raw, v)
	return v, err
}

func staleReview(v *pb.CounterofferReview) bool {
	for _, d := range v.Decisions {
		if d.NegotiationId == v.Current.NegotiationId && d.ProposalVersion == v.Current.ProposalVersion && d.Result == pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE {
			return true
		}
	}
	return false
}

// The periodic path is the only client -> agent counteroffer call. HTTP is made
// before the client transaction, and the live grant is rechecked afterwards.
func (s *Service) RunCounteroffer(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.ReconcileCounteroffers(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("counteroffer access reconciliation pending", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
