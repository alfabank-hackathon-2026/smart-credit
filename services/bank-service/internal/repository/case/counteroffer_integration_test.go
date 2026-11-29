package caserepository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
)

// Each scenario uses an isolated transaction and rolls back its complete fixture.
// Set BANK_DATABASE_URL to a disposable database with current bank migrations.
func reviewFixture(t *testing.T) (pgx.Tx, *Repository, decide.Input, *partnerpb.Attribution) {
	t.Helper()
	tx, in := counterOfferFixture(t)
	ctx := t.Context()
	seedDecisionAssessment(t, ctx, tx, in.CaseID)
	var org uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT org_id FROM cases WHERE id=$1", in.CaseID).Scan(&org); err != nil {
		t.Fatal(err)
	}
	a := &partnerpb.Attribution{ApplicationId: in.CaseID.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), Channel: partnerpb.Attribution_AGENT, FixedAt: timestamppb.Now()}
	if err := settlement.CaptureApplication(ctx, tx, in.CaseID, org, a, "7707083893"); err != nil {
		t.Fatal(err)
	}
	r := New(tx)
	r.EnableCounterofferReview(true)
	return tx, r, in, a
}

func loadReview(t *testing.T, tx pgx.Tx, app uuid.UUID) partner.BankCounterofferReview {
	t.Helper()
	v, err := counteroffer.Get(t.Context(), tx, app)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func reviewCommand(a *partnerpb.Attribution, review partner.BankCounterofferReview, action partnerpb.CounterofferAction, sequence int64) *partnerpb.PartnerEvent {
	comment := "Please retain the offered amount and revise the rate"
	d := &partnerpb.CounterofferDecision{DecisionId: uuid.NewString(), NegotiationId: review.Review.Current.NegotiationId.String(), ProposalVersion: review.Review.Current.ProposalVersion, AgentId: a.OriginatingAgentId, Action: action, DecidedAt: timestamppb.Now(), Result: partnerpb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING}
	if action == partnerpb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES {
		d.Comment = &comment
	}
	return &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: a.ApplicationId, AggregateVersion: sequence, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(), Payload: &partnerpb.PartnerEvent_CounterofferDecisionAuthorized{CounterofferDecisionAuthorized: &partnerpb.CounterofferDecisionAuthorized{ApplicationId: a.ApplicationId, CaseId: a.CaseId, PartnerId: a.PartnerId, AssignmentId: uuid.NewString(), GrantId: uuid.NewString(), GrantVersion: 1, AccessRevision: 1, ExpectedReviewVersion: review.Review.Version, Decision: d}}}
}

func applyReviewCommand(t *testing.T, tx pgx.Tx, e *partnerpb.PartnerEvent) {
	t.Helper()
	if err := counteroffer.Apply(t.Context(), tx, e); err != nil {
		t.Fatal(err)
	}
	if command := e.GetCounterofferDecisionAuthorized(); command != nil {
		var actorType string
		var actorID uuid.UUID
		var details map[string]any
		if err := tx.QueryRow(t.Context(), `SELECT actor_type,actor_id,details FROM audit_log WHERE case_id=$1 AND action='COUNTEROFFER_DECISION' AND details->>'decision_id'=$2`, e.AggregateId, command.Decision.DecisionId).Scan(&actorType, &actorID, &details); err != nil {
			t.Fatal(err)
		}
		if actorType != "AGENT" || actorID.String() != command.Decision.AgentId || details["assignment_id"] != command.AssignmentId || details["grant_id"] != command.GrantId || details["partner_id"] != command.PartnerId {
			t.Fatalf("agent decision audit lost command identity: %s %s %v", actorType, actorID, details)
		}
	}
}

func reviewReplacement(in decide.Input, view partner.BankCounterofferReview) partner.CounterofferReplacement {
	comment := "Private bank revision explanation"
	return partner.CounterofferReplacement{NegotiationId: view.Review.Current.NegotiationId, ProposalVersion: view.Review.Current.ProposalVersion, BankExplanation: "Reviewed terms for the agency", InternalComment: &comment, Offer: partner.CounterofferBankOfferInput{ProductId: in.Offer.ProductID, Amount: common.Money{AmountKopecks: in.Offer.AmountKopecks, Currency: "RUB"}, TermMonths: in.Offer.TermMonths, RateBps: in.Offer.RateBPS}}
}

func TestAgentCounterofferWaitsWithoutBorrowerOffer(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	result, err := r.Decide(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "AGENT_NEGOTIATION" || result.Offer != nil {
		t.Fatalf("intermediate state leaks offer: %+v", result)
	}
	view := loadReview(t, tx, in.CaseID)
	if view.Review.Current.Status != "PENDING_AGENT" || view.Review.Current.CaseId.String() != a.CaseId || view.Review.Current.PartnerId.String() != a.PartnerId || view.Review.Current.ProposalVersion != 1 || view.Review.Version != 1 {
		t.Fatalf("review = %+v", view)
	}
	var raw []byte
	if err = tx.QueryRow(t.Context(), testDecisionPayload, in.CaseID.String()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var e eventspb.Event
	if err = proto.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	p := e.GetApplicationPublicStatePublished()
	if p.GetStatus() != eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION || p.ActiveOffer != nil || p.GetPublicReason() != "" || p.GetStageLabel() != "Условия согласовываются" {
		t.Fatalf("unsafe waiting state = %v", p)
	}
	if bytes.Contains(raw, []byte(in.Comment)) || bytes.Contains(raw, []byte(in.PublicReason)) {
		t.Fatal("waiting state contains private/intermediate explanation")
	}
}

func TestAgentCounterofferRequestReplaceApproveAndReplay(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	ctx := t.Context()
	if _, err := r.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	request := reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES, 1)
	applyReviewCommand(t, tx, request)
	requested := loadReview(t, tx, in.CaseID)
	if requested.Review.Current.Status != "CHANGES_REQUESTED" || len(requested.Review.Decisions) != 1 || requested.Review.Decisions[0].Result != "APPLIED" || requested.Review.Version <= initial.Review.Version {
		t.Fatalf("request changes = %+v", requested)
	}
	key := uuid.New()
	body := reviewReplacement(in, requested)
	replacement, err := r.ReplaceCounteroffer(ctx, in.CaseID, in.AnalystID, key, requested.Review.Version, body)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Review.Current.ProposalVersion != 2 || replacement.Review.Current.NegotiationId != initial.Review.Current.NegotiationId || replacement.Review.Current.Status != "PENDING_AGENT" || len(replacement.Review.Revisions) != 2 || replacement.Review.Revisions[0].Status != "SUPERSEDED" || len(replacement.Review.Decisions) != 1 {
		t.Fatalf("replacement/history = %+v", replacement)
	}
	replay, err := r.ReplaceCounteroffer(ctx, in.CaseID, in.AnalystID, key, requested.Review.Version, body)
	if err != nil || replay.Review.Version != replacement.Review.Version {
		t.Fatalf("replacement replay = %+v, %v", replay, err)
	}
	body.BankExplanation = "Changed payload under same key"
	if _, err = r.ReplaceCounteroffer(ctx, in.CaseID, in.AnalystID, key, requested.Review.Version, body); !errors.Is(err, counteroffer.ErrIdempotency) {
		t.Fatalf("changed replay = %v", err)
	}
	approval := reviewCommand(a, replacement, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 2)
	applyReviewCommand(t, tx, approval)
	approved := loadReview(t, tx, in.CaseID)
	if approved.Review.Current.Status != "APPROVED" || approved.Review.Current.FinalOfferId == nil || len(approved.Review.Decisions) != 2 || approved.Review.Decisions[1].Result != "APPLIED" || approved.Review.Decisions[1].FinalOfferId == nil || *approved.Review.Decisions[1].FinalOfferId != *approved.Review.Current.FinalOfferId {
		t.Fatalf("approval = %+v", approved)
	}
	applyReviewCommand(t, tx, approval)
	redelivered := proto.Clone(approval).(*partnerpb.PartnerEvent)
	redelivered.EventId = uuid.NewString()
	redelivered.AggregateVersion = 3
	applyReviewCommand(t, tx, redelivered)
	afterReplay := loadReview(t, tx, in.CaseID)
	if afterReplay.Review.Version != approved.Review.Version || len(afterReplay.Review.Decisions) != len(approved.Review.Decisions) {
		t.Fatal("transport replay modified review")
	}
	assertFinalReviewOffer(t, tx, approved)
	assertReviewApprovalPublication(t, tx, approved)
}

func assertFinalReviewOffer(t *testing.T, tx pgx.Tx, approved partner.BankCounterofferReview) {
	t.Helper()
	var finalCount int
	var kind string
	var amount int64
	var term, rate int
	var credit []byte
	var expiry time.Time
	err := tx.QueryRow(t.Context(), `SELECT kind,amount_kopecks,term_months,rate_bps,credit_terms,expires_at FROM offers WHERE id=$1`, *approved.Review.Current.FinalOfferId).Scan(&kind, &amount, &term, &rate, &credit, &expiry)
	if err != nil {
		t.Fatal(err)
	}
	terms := approved.Review.Current.ProposedTerms
	if kind != "OFFER" || amount != terms.Amount.AmountKopecks || term != terms.TermMonths || rate != terms.RateBps || !expiry.Equal(approved.Review.Current.ExpiresAt) {
		t.Fatalf("financial terms changed at approval: %s %d %d %d %v", kind, amount, term, rate, expiry)
	}
	var actual, expected any
	if err = json.Unmarshal(credit, &actual); err != nil {
		t.Fatal(err)
	}
	expectedRaw, err := json.Marshal(terms.CreditTerms)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(expectedRaw, &expected); err != nil {
		t.Fatal(err)
	}
	// Compare the full database terms with the immutable internal source too. This
	// catches changed payment dates/limits which the public summary might omit.
	var exactCopy bool
	if err = tx.QueryRow(t.Context(), `SELECT f.credit_terms=s.credit_terms AND f.expires_at=s.expires_at AND f.amount_kopecks=s.amount_kopecks AND f.rate_bps=s.rate_bps AND f.term_months=s.term_months FROM offers f JOIN bank_counteroffer_revisions r ON r.negotiation_id=f.source_negotiation_id AND r.proposal_version=f.source_proposal_version JOIN offers s ON s.id=r.bank_offer_id WHERE f.id=$1`, *approved.Review.Current.FinalOfferId).Scan(&exactCopy); err != nil || !exactCopy {
		t.Fatalf("full financial copy differs: %v, %v (DB=%v public=%v)", exactCopy, err, actual, expected)
	}
	if err = tx.QueryRow(t.Context(), `SELECT count(*) FROM offers WHERE case_id=$1 AND kind='OFFER'`, approved.Review.Current.ApplicationId).Scan(&finalCount); err != nil || finalCount != 1 {
		t.Fatalf("final offer count=%d err=%v", finalCount, err)
	}
}

func TestAgentCounterofferStaleDecisionIsDurableTerminalResult(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	ctx := t.Context()
	if _, err := r.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	oldApproval := reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1)
	replaced, err := r.ReplaceCounteroffer(ctx, in.CaseID, in.AnalystID, uuid.New(), initial.Review.Version, reviewReplacement(in, initial))
	if err != nil {
		t.Fatal(err)
	}
	applyReviewCommand(t, tx, oldApproval)
	stale := loadReview(t, tx, in.CaseID)
	if stale.Review.Current.ProposalVersion != replaced.Review.Current.ProposalVersion || stale.Review.Current.Status != "PENDING_AGENT" || len(stale.Review.Decisions) != 1 || stale.Review.Decisions[0].Result != "STALE_VERSION" || stale.Review.Current.FinalOfferId != nil {
		t.Fatalf("old approval affected new version: %+v", stale)
	}
	applyReviewCommand(t, tx, oldApproval)
	if again := loadReview(t, tx, in.CaseID); again.Review.Version != stale.Review.Version || len(again.Review.Decisions) != 1 {
		t.Fatal("terminal stale decision was processed again")
	}
}

func TestAgentCounterofferReplacementRequiresCurrentBankAssignee(t *testing.T) {
	tx, r, in, _ := reviewFixture(t)
	ctx := t.Context()
	if _, err := r.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	if _, err := r.ReplaceCounteroffer(ctx, in.CaseID, uuid.New(), uuid.New(), initial.Review.Version, reviewReplacement(in, initial)); !errors.Is(err, counteroffer.ErrForbidden) {
		t.Fatalf("foreign analyst revision = %v", err)
	}
	if after := loadReview(t, tx, in.CaseID); after.Review.Version != initial.Review.Version {
		t.Fatal("foreign analyst modified review")
	}
}

func TestAgentCounterofferRouteCannotReplaceTermsOrRollback(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	if _, err := r.Decide(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	route := func(sequence, version int64, blocked bool) *partnerpb.PartnerEvent {
		p := &partnerpb.CounterofferRoute{Version: version, Recipient: partnerpb.CounterofferRoute_ASSIGNED_AGENT, AssignedAgentId: &a.OriginatingAgentId, CheckedAt: timestamppb.Now()}
		if blocked {
			p.Recipient = partnerpb.CounterofferRoute_BLOCKED
			p.AssignedAgentId = nil
			p.BlockReason = partnerpb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED
		}
		return &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: in.CaseID.String(), AggregateVersion: sequence, OccurredAt: timestamppb.Now(), Payload: &partnerpb.PartnerEvent_CounterofferRouted{CounterofferRouted: &partnerpb.CounterofferRouted{ApplicationId: a.ApplicationId, CaseId: a.CaseId, PartnerId: a.PartnerId, ProposalVersion: initial.Review.Current.ProposalVersion, ReviewVersion: initial.Review.Version, Route: p}}}
	}
	applyReviewCommand(t, tx, route(2, 2, true))
	applyReviewCommand(t, tx, route(1, 1, false))
	after := loadReview(t, tx, in.CaseID)
	if after.Review.Route.Version != 2 || after.Review.Route.Recipient != "BLOCKED" || after.Review.Current.ProposalVersion != initial.Review.Current.ProposalVersion || after.Review.Current.ProposedTerms.Amount.AmountKopecks != initial.Review.Current.ProposedTerms.Amount.AmountKopecks {
		t.Fatalf("route rollback or financial mutation = %+v", after)
	}
	// A grant revocation after client command commit does not retroactively
	// invalidate that command. Bank checks its own state/expiry, not route access.
	approval := reviewCommand(a, after, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1)
	applyReviewCommand(t, tx, approval)
	if approved := loadReview(t, tx, in.CaseID); approved.Review.Current.Status != "APPROVED" {
		t.Fatalf("later route revocation retroactively rejected authorized command: %+v", approved)
	}
}

func TestAgentCounterofferFirstClientRouteVersionOneReplacesPendingSentinel(t *testing.T) {
	tx, repo, in, a := reviewFixture(t)
	if _, err := repo.Decide(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	e := &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: a.ApplicationId, AggregateVersion: 1, OccurredAt: timestamppb.Now(), Payload: &partnerpb.PartnerEvent_CounterofferRouted{CounterofferRouted: &partnerpb.CounterofferRouted{ApplicationId: a.ApplicationId, CaseId: a.CaseId, PartnerId: a.PartnerId, ProposalVersion: initial.Review.Current.ProposalVersion, ReviewVersion: initial.Review.Version, Route: &partnerpb.CounterofferRoute{Version: 1, Recipient: partnerpb.CounterofferRoute_ASSIGNED_AGENT, AssignedAgentId: &a.OriginatingAgentId, CheckedAt: timestamppb.Now()}}}}
	applyReviewCommand(t, tx, e)
	after := loadReview(t, tx, in.CaseID)
	if after.Review.Route.Version != 1 || after.Review.Route.Recipient != "ASSIGNED_AGENT" || after.Review.Route.AssignedAgentId == nil || after.Review.Route.AssignedAgentId.String() != a.OriginatingAgentId || after.Review.Version != initial.Review.Version {
		t.Fatalf("first client-owned route = %+v", after.Review.Route)
	}
}

func TestAgentCounterofferExpiryKeepsApplicationOpen(t *testing.T) {
	for _, throughWorker := range []bool{false, true} {
		t.Run(map[bool]string{false: "decision", true: "expiry_worker"}[throughWorker], func(t *testing.T) {
			tx, r, in, a := reviewFixture(t)
			ctx := t.Context()
			if _, err := r.Decide(ctx, in); err != nil {
				t.Fatal(err)
			}
			initial := loadReview(t, tx, in.CaseID)
			later := initial.Review.Current.ExpiresAt.Add(time.Second)
			if throughWorker {
				changed, err := counteroffer.ExpireOne(ctx, tx, later)
				if err != nil || !changed {
					t.Fatalf("expiry worker = %v, %v", changed, err)
				}
			}
			approval := reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1)
			if err := counteroffer.ApplyAt(ctx, tx, approval, later); err != nil {
				t.Fatal(err)
			}
			view := loadReview(t, tx, in.CaseID)
			if view.Review.Current.Status != "EXPIRED" || len(view.Review.Decisions) != 1 || view.Review.Decisions[0].Result != "EXPIRED" || view.Review.Current.FinalOfferId != nil {
				t.Fatalf("expiry result = %+v", view)
			}
			var status string
			var finals int
			if err := tx.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM offers WHERE case_id=$1 AND kind='OFFER') FROM cases WHERE id=$1`, in.CaseID).Scan(&status, &finals); err != nil || status != "AGENT_NEGOTIATION" || finals != 0 {
				t.Fatalf("expiry closed/issued application: status=%s finals=%d err=%v", status, finals, err)
			}
		})
	}
}

func TestAgentCounterofferBankReassessmentInvalidatesApproval(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	ctx := t.Context()
	if _, err := r.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	if _, err := tx.Exec(ctx, "UPDATE cases SET assessment_generation=assessment_generation+1 WHERE id=$1", in.CaseID); err != nil {
		t.Fatal(err)
	}
	approval := reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1)
	applyReviewCommand(t, tx, approval)
	after := loadReview(t, tx, in.CaseID)
	if after.Review.Current.Status != "PENDING_AGENT" || after.Review.Current.FinalOfferId != nil || len(after.Review.Decisions) != 1 || after.Review.Decisions[0].Result != "TERMS_STALE" {
		t.Fatalf("outdated bank assessment approved: %+v", after)
	}
	applyReviewCommand(t, tx, approval)
	if _, err := tx.Exec(ctx, "UPDATE cases SET assessment_generation=assessment_generation-1 WHERE id=$1", in.CaseID); err != nil {
		t.Fatal(err)
	}
	restoredApproval := reviewCommand(a, after, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 2)
	applyReviewCommand(t, tx, restoredApproval)
	if restored := loadReview(t, tx, in.CaseID); restored.Review.Current.FinalOfferId != nil || len(restored.Review.Decisions) != 2 || restored.Review.Decisions[1].Result != "TERMS_STALE" {
		t.Fatalf("bank-stale proposal became eligible after restoring old assessment: %+v", restored)
	}
}

func TestAgentCounterofferRejectsChangedEventAndDecisionPayload(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	if _, err := r.Decide(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	request := reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES, 1)
	applyReviewCommand(t, tx, request)
	changed := proto.Clone(request).(*partnerpb.PartnerEvent)
	otherComment := "A different instruction"
	changed.GetCounterofferDecisionAuthorized().Decision.Comment = &otherComment
	if err := counteroffer.Apply(t.Context(), tx, changed); !errors.Is(err, counteroffer.ErrIdempotency) {
		t.Fatalf("event ID accepted changed payload: %v", err)
	}
	changed.EventId = uuid.NewString()
	changed.AggregateVersion++
	if err := counteroffer.Apply(t.Context(), tx, changed); !errors.Is(err, counteroffer.ErrIdempotency) {
		t.Fatalf("decision ID accepted changed payload: %v", err)
	}
	if after := loadReview(t, tx, in.CaseID); len(after.Review.Decisions) != 1 || after.Review.Decisions[0].Comment == nil || *after.Review.Decisions[0].Comment != request.GetCounterofferDecisionAuthorized().Decision.GetComment() {
		t.Fatal("changed payload rewrote original decision")
	}
}

func TestAgentCounterofferOriginalProjectionOmitsPrivateDossier(t *testing.T) {
	tx, r, in, _ := reviewFixture(t)
	document := uuid.NewString()
	privateName := "Private guarantor name"
	dossier := map[string]any{"credit_request": map[string]any{"financing_mode": "FINANCING_MODE_SINGLE", "securities": []any{map[string]any{"kind": "SECURITY_KIND_GUARANTEE", "provider_name": privateName, "document_ids": []string{document}}}}}
	raw, err := json.Marshal(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), "UPDATE cases SET application_snapshot=$2 WHERE id=$1", in.CaseID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), "DELETE FROM assessments WHERE case_id=$1", in.CaseID); err != nil {
		t.Fatal(err)
	}
	seedDecisionAssessment(t, t.Context(), tx, in.CaseID)
	if _, err = r.Decide(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	view := loadReview(t, tx, in.CaseID)
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(document)) || bytes.Contains(encoded, []byte(privateName)) || bytes.Contains(encoded, []byte(in.Comment)) || bytes.Contains(encoded, []byte("assessment")) {
		t.Fatalf("private dossier leaked into safe review: %s", encoded)
	}
	if view.Review.Current.OriginalTerms.SecurityKinds == nil || len(*view.Review.Current.OriginalTerms.SecurityKinds) != 1 || (*view.Review.Current.OriginalTerms.SecurityKinds)[0] != "GUARANTEE" {
		t.Fatalf("safe security kind not retained: %+v", view.Review.Current.OriginalTerms)
	}
}

func TestAgentCounterofferRevisionCannotBeRewritten(t *testing.T) {
	tx, r, in, _ := reviewFixture(t)
	ctx := t.Context()
	if _, err := r.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	view := loadReview(t, tx, in.CaseID)
	if _, err := tx.Exec(ctx, "SAVEPOINT immutable_revision_test"); err != nil {
		t.Fatal(err)
	}
	_, updateErr := tx.Exec(ctx, `UPDATE bank_counteroffer_revisions SET snapshot='changed'::bytea WHERE negotiation_id=$1 AND proposal_version=$2`, view.Review.Current.NegotiationId, view.Review.Current.ProposalVersion)
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT immutable_revision_test"); err != nil {
		t.Fatal(err)
	}
	if updateErr == nil {
		t.Fatal("database allowed immutable banking terms to be rewritten")
	}
	if after := loadReview(t, tx, in.CaseID); after.Review.Current.ProposedTerms.Amount.AmountKopecks != view.Review.Current.ProposedTerms.Amount.AmountKopecks {
		t.Fatal("immutable terms changed")
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT immutable_offer_test"); err != nil {
		t.Fatal(err)
	}
	_, updateErr = tx.Exec(ctx, `UPDATE offers SET amount_kopecks=amount_kopecks+1 WHERE id=(SELECT bank_offer_id FROM bank_counteroffer_revisions WHERE negotiation_id=$1 AND proposal_version=$2)`, view.Review.Current.NegotiationId, view.Review.Current.ProposalVersion)
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT immutable_offer_test"); err != nil {
		t.Fatal(err)
	}
	if updateErr == nil {
		t.Fatal("database allowed financial source offer to be rewritten")
	}
}

func TestAgentCounterofferLegacyBackfillRequiresReadinessAndIsIdempotent(t *testing.T) {
	tx, repo, in, _ := reviewFixture(t)
	ctx := t.Context()
	repo.EnableCounterofferReview(false)
	legacy, err := repo.Decide(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Status != "COUNTER_OFFER" || legacy.Offer == nil {
		t.Fatalf("legacy counter = %+v", legacy)
	}
	var before []byte
	if err = tx.QueryRow(ctx, "SELECT credit_terms FROM offers WHERE id=$1", legacy.Offer.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for _, readiness := range []counteroffer.MigrationReadiness{{}, {ClientProtectionEnabled: true}, {ClientCommandsDrained: true}} {
		if changed, err := counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, readiness); changed || !errors.Is(err, counteroffer.ErrState) {
			t.Fatalf("backfill without client fence = %v, %v", changed, err)
		}
	}
	ready := counteroffer.MigrationReadiness{ClientProtectionEnabled: true, ClientCommandsDrained: true}
	if changed, err := counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, ready); err != nil || !changed {
		t.Fatalf("selected legacy backfill = %v, %v", changed, err)
	}
	view := loadReview(t, tx, in.CaseID)
	if view.Review.Current.SourceOfferId == nil || *view.Review.Current.SourceOfferId != legacy.Offer.ID || view.Review.Current.Status != "PENDING_AGENT" || !view.Review.Current.ExpiresAt.Equal(legacy.Offer.ExpiresAt) {
		t.Fatalf("legacy provenance/expiry = %+v", view)
	}
	if changed, err := counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, ready); changed || err != nil {
		t.Fatalf("backfill replay = %v, %v", changed, err)
	}
	var after []byte
	var status string
	if err = tx.QueryRow(ctx, "SELECT credit_terms,status FROM offers WHERE id=$1", legacy.Offer.ID).Scan(&after, &status); err != nil || !bytes.Equal(before, after) || status != "NEGOTIATION" {
		t.Fatalf("backfill recalculated terms: status=%s before=%s after=%s err=%v", status, before, after, err)
	}
}

func TestAgentCounterofferLegacyBackfillPreservesAcceptedAndSigned(t *testing.T) {
	for _, offerStatus := range []string{"ACCEPTED", "SIGNED"} {
		t.Run(offerStatus, func(t *testing.T) {
			tx, repo, in, _ := reviewFixture(t)
			ctx := t.Context()
			repo.EnableCounterofferReview(false)
			legacy, err := repo.Decide(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, `UPDATE offers SET status=$2,accepted_at=clock_timestamp(),signed_at=CASE WHEN $2='SIGNED' THEN clock_timestamp() END WHERE id=$1`, legacy.Offer.ID, offerStatus); err != nil {
				t.Fatal(err)
			}
			if changed, err := counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, counteroffer.MigrationReadiness{ClientProtectionEnabled: true, ClientCommandsDrained: true}); changed || !errors.Is(err, counteroffer.ErrState) {
				t.Fatalf("accepted legacy backfill = %v, %v", changed, err)
			}
			var status string
			if err = tx.QueryRow(ctx, "SELECT status FROM offers WHERE id=$1", legacy.Offer.ID).Scan(&status); err != nil || status != offerStatus {
				t.Fatalf("historical offer modified: status=%s err=%v", status, err)
			}
		})
	}
}

func TestAgentCounterofferLegacyExpiredBackfillKeepsApplicationOpen(t *testing.T) {
	tx, repo, in, _ := reviewFixture(t)
	ctx := t.Context()
	repo.EnableCounterofferReview(false)
	legacy, err := repo.Decide(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE offers SET created_at=clock_timestamp()-interval '2 hours',expires_at=clock_timestamp()-interval '1 hour' WHERE id=$1`, legacy.Offer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE assessments SET created_at=clock_timestamp()-interval '3 hours' WHERE case_id=$1`, in.CaseID); err != nil {
		t.Fatal(err)
	}
	if changed, err := counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, counteroffer.MigrationReadiness{ClientProtectionEnabled: true, ClientCommandsDrained: true}); err != nil || !changed {
		t.Fatalf("expired legacy migration = %v, %v", changed, err)
	}
	view := loadReview(t, tx, in.CaseID)
	if view.Review.Current.Status != "EXPIRED" || view.Review.Current.FinalOfferId != nil || view.Review.Current.SourceOfferId == nil || *view.Review.Current.SourceOfferId != legacy.Offer.ID {
		t.Fatalf("expired legacy review = %+v", view)
	}
	var status string
	var finals int
	if err = tx.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM offers WHERE case_id=$1 AND kind='OFFER') FROM cases WHERE id=$1`, in.CaseID).Scan(&status, &finals); err != nil || status != "AGENT_NEGOTIATION" || finals != 0 {
		t.Fatalf("expired migration closed application: %s finals=%d err=%v", status, finals, err)
	}
	var snapshots int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM partner_stream_outbox WHERE aggregate_id=$1 AND topic='partner.counteroffer.bank'`, in.CaseID).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("expired migration should publish one complete snapshot: %d, %v", snapshots, err)
	}
}

func reviewConcurrentPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	// Independent connections need committed fixtures. A private schema provides
	// real migrations and row locks while retaining complete fixture cleanup.
	databaseURL := os.Getenv("BANK_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := "counteroffer_race_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	t.Setenv("BANK_DATABASE_URL", parsed.String())
	pool, err := pgxpool.New(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("find bank migrations: count=%d, %v", len(files), err)
	}
	for _, filename := range files {
		raw, readErr := os.ReadFile(filename)
		if readErr != nil {
			t.Fatal(readErr)
		}
		up, _, found := strings.Cut(string(raw), "-- +goose Down")
		if !found {
			t.Fatalf("missing migration boundary in %s", filename)
		}
		if _, err = pool.Exec(ctx, up); err != nil {
			t.Fatalf("migrate race schema (%s): %v", filename, err)
		}
	}
	return pool
}

func TestAgentCounterofferConcurrentApprovalsIssueOneFinalOffer(t *testing.T) {
	pool := reviewConcurrentPool(t)
	ctx := t.Context()
	var err error
	tx, repo, in, a := reviewFixture(t)
	if _, err = repo.Decide(ctx, in); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	commands := []*partnerpb.PartnerEvent{reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1), reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 2)}
	start := make(chan struct{})
	errorsFound := make(chan error, 2)
	var workers sync.WaitGroup
	for _, command := range commands {
		workers.Add(1)
		go func(e *partnerpb.PartnerEvent) {
			defer workers.Done()
			<-start
			errorsFound <- pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return counteroffer.Apply(ctx, tx, e) })
		}(command)
	}
	close(start)
	workers.Wait()
	close(errorsFound)
	for err = range errorsFound {
		if err != nil {
			t.Fatal(err)
		}
	}
	view, err := counteroffer.Get(ctx, pool, in.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	results := map[partner.CounterofferDecisionResult]int{}
	for _, decision := range view.Review.Decisions {
		results[decision.Result]++
	}
	if view.Review.Current.Status != "APPROVED" || len(view.Review.Decisions) != 2 || results["APPLIED"] != 1 || results["STATE_CONFLICT"] != 1 {
		t.Fatalf("competing decisions = %+v", view)
	}
	var finals, loans int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM offers WHERE case_id=$1 AND kind='OFFER'),(SELECT count(*) FROM loans WHERE application_id=$1)`, in.CaseID).Scan(&finals, &loans); err != nil || finals != 1 || loans != 0 {
		t.Fatalf("race finals=%d loans=%d error=%v", finals, loans, err)
	}
}

func TestAgentCounterofferExpiresWhileAuthorizedCommandWaitsForCaseLock(t *testing.T) {
	pool := reviewConcurrentPool(t)
	ctx := t.Context()
	tx, repo, in, a := reviewFixture(t)
	repo.EnableCounterofferReview(false)
	legacy, err := repo.Decide(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// The source is still a mutable legacy AVAILABLE offer here; freeze it only
	// after assigning the short deadline. No agreed revision is rewritten.
	if _, err = tx.Exec(ctx, `UPDATE offers SET expires_at=clock_timestamp()+interval '2 seconds' WHERE id=$1`, legacy.Offer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = counteroffer.BackfillOne(ctx, tx, in.CaseID, legacy.Version, counteroffer.MigrationReadiness{ClientProtectionEnabled: true, ClientCommandsDrained: true}); err != nil {
		t.Fatal(err)
	}
	initial := loadReview(t, tx, in.CaseID)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.Background()) }()
	if _, err = holder.Exec(ctx, "SELECT id FROM cases WHERE id=$1 FOR UPDATE", in.CaseID); err != nil {
		t.Fatal(err)
	}
	consumer, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = holder.Rollback(context.Background())
		consumer.Release()
	}()
	var backend int
	if err = consumer.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&backend); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- pgx.BeginFunc(ctx, consumer, func(commandTx pgx.Tx) error {
			return counteroffer.Apply(ctx, commandTx, reviewCommand(a, initial, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, 1))
		})
	}()
	var blocked bool
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if err = pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND wait_event_type='Lock')", backend).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("authorized command did not wait for the case lock")
	}
	if _, err = holder.Exec(ctx, "SELECT pg_sleep(GREATEST(EXTRACT(EPOCH FROM $1::timestamptz-clock_timestamp()),0)+0.05)", initial.Review.Current.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	if err = holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	view, err := counteroffer.Get(ctx, pool, in.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Review.Current.Status != "EXPIRED" || view.Review.Current.FinalOfferId != nil || len(view.Review.Decisions) != 1 || view.Review.Decisions[0].Result != "EXPIRED" {
		t.Fatalf("command used pre-lock bank time: %+v", view)
	}
}

func assertReviewApprovalPublication(t *testing.T, tx pgx.Tx, approved partner.BankCounterofferReview) {
	t.Helper()
	ctx := t.Context()
	var raw []byte
	var err error
	if err = tx.QueryRow(ctx, `SELECT payload FROM outbox WHERE aggregate_id=$1 ORDER BY aggregate_version DESC LIMIT 1`, approved.Review.Current.ApplicationId.String()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var public eventspb.Event
	if err = proto.Unmarshal(raw, &public); err != nil {
		t.Fatal(err)
	}
	final := public.GetApplicationPublicStatePublished().GetActiveOffer()
	if final.GetOfferId() != approved.Review.Current.FinalOfferId.String() || final.GetSourceCounteroffer().GetNegotiationId() != approved.Review.Current.NegotiationId.String() || final.GetSourceCounteroffer().GetProposalVersion() != approved.Review.Current.ProposalVersion {
		t.Fatalf("final public offer provenance = %v", final)
	}
	var bankSnapshots int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM partner_stream_outbox WHERE aggregate_id=$1 AND topic='partner.counteroffer.bank'`, approved.Review.Current.ApplicationId).Scan(&bankSnapshots); err != nil || bankSnapshots != 4 {
		t.Fatalf("snapshot outbox count=%d err=%v", bankSnapshots, err)
	}
	var loans int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM loans WHERE application_id=$1", approved.Review.Current.ApplicationId).Scan(&loans); err != nil || loans != 0 {
		t.Fatalf("agent approval opened a loan: count=%d err=%v", loans, err)
	}
}

func TestAgentCounterofferDeclineAndReplay(t *testing.T) {
	tx, r, in, a := reviewFixture(t)
	if _, err := r.Decide(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	view := loadReview(t, tx, in.CaseID)
	decline := reviewCommand(a, view, partnerpb.CounterofferAction_COUNTEROFFER_ACTION_DECLINE, 1)
	applyReviewCommand(t, tx, decline)
	after := loadReview(t, tx, in.CaseID)
	if after.Review.Current.Status != "DECLINED" || len(after.Review.Decisions) != 1 || after.Review.Decisions[0].Result != "APPLIED" {
		t.Fatalf("decline = %+v", after)
	}
	applyReviewCommand(t, tx, decline)
	redelivered := proto.Clone(decline).(*partnerpb.PartnerEvent)
	redelivered.EventId = uuid.NewString()
	redelivered.AggregateVersion = 2
	applyReviewCommand(t, tx, redelivered)
	var status string
	if err := tx.QueryRow(t.Context(), `SELECT status FROM cases WHERE id=$1`, in.CaseID).Scan(&status); err != nil || status != "CANCELLED" {
		t.Fatalf("declined case = %s %v", status, err)
	}
	var pending int
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM offers WHERE case_id=$1 AND status IN ('NEGOTIATION','AVAILABLE','ACCEPTED')`, in.CaseID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("live offers after decline = %d %v", pending, err)
	}
	var audits int
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE case_id=$1 AND action='COUNTEROFFER_DECISION'`, in.CaseID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("duplicate decline audit = %d %v", audits, err)
	}
	afterReplay := loadReview(t, tx, in.CaseID)
	if afterReplay.Review.Version != after.Review.Version || len(afterReplay.Review.Decisions) != 1 {
		t.Fatal("replayed decline changed review")
	}
}
