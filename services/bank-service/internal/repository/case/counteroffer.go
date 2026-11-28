package caserepository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) EnableCounterofferReview(enabled bool) { r.counterofferEnabled = enabled }

// ReplaceCounteroffer is called in the HTTP transaction. The case lock orders
// replacement, agent commands, cancellation and banking reassignment.
func (r *Repository) ReplaceCounteroffer(ctx context.Context, app, actor, key uuid.UUID, expected int64, body partner.CounterofferReplacement) (partner.BankCounterofferReview, error) {
	empty := partner.BankCounterofferReview{}
	if !r.counterofferEnabled {
		return empty, counteroffer.ErrState
	}
	q := transaction.QueryerFromContext(ctx, r.db)
	var state string
	var assignee *uuid.UUID
	var cv int64
	err := q.QueryRow(ctx, `SELECT status,assignee_id,version FROM cases WHERE id=$1 FOR UPDATE`, app).Scan(&state, &assignee, &cv)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, counteroffer.ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	if assignee == nil || *assignee != actor {
		return empty, counteroffer.ErrForbidden
	}
	raw, err := json.Marshal(struct {
		App     uuid.UUID
		Version int64
		Body    partner.CounterofferReplacement
	}{app, expected, body})
	if err != nil {
		return empty, err
	}
	hash := sha256.Sum256(raw)
	const route = "POST /backoffice/applications/{application_id}/counteroffer-review/revisions"
	var reserved int
	err = q.QueryRow(ctx, reserveDecisionKey, actor, route, key, hash[:]).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		var old, stored []byte
		if err = q.QueryRow(ctx, readDecisionKey, actor, route, key).Scan(&old, &stored); err != nil {
			return empty, err
		}
		if !bytes.Equal(old, hash[:]) {
			return empty, counteroffer.ErrIdempotency
		}
		err = json.Unmarshal(stored, &empty)
		return empty, err
	}
	if err != nil {
		return empty, err
	}
	review, err := counteroffer.Load(ctx, q, app)
	if err != nil {
		return empty, err
	}
	if review.Version != expected || review.Current.NegotiationId != body.NegotiationId.String() || review.Current.ProposalVersion != body.ProposalVersion {
		return empty, counteroffer.ErrVersion
	}
	if state != "AGENT_NEGOTIATION" && state != "MANUAL_REVIEW" {
		return empty, counteroffer.ErrState
	}
	// A recheck can return to manual review, but never replace a currently available,
	// accepted or signed final offer or any existing contract.
	var protected bool
	if err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM offers WHERE case_id=$1 AND status IN('AVAILABLE','ACCEPTED','SIGNED')) OR EXISTS(SELECT 1 FROM cases WHERE id=$1 AND loan_id IS NOT NULL)`, app).Scan(&protected); err != nil {
		return empty, err
	}
	if protected {
		return empty, counteroffer.ErrState
	}
	comment := ""
	if body.InternalComment != nil {
		comment = *body.InternalComment
	}
	in := decide.Input{CaseID: app, AnalystID: actor, Outcome: "COUNTER", Comment: comment, PublicReason: body.BankExplanation, ClientText: body.BankExplanation, Offer: &decide.Offer{ProductID: body.Offer.ProductId, AmountKopecks: body.Offer.Amount.AmountKopecks, TermMonths: body.Offer.TermMonths, RateBPS: body.Offer.RateBps}}
	if app == uuid.Nil || actor == uuid.Nil || key == uuid.Nil || expected < 1 || body.Offer.Amount.Currency != "RUB" || strings.TrimSpace(body.BankExplanation) == "" {
		return empty, counteroffer.ErrInvalid
	}
	if body.Offer.CreditTerms != nil {
		raw, err = json.Marshal(body.Offer.CreditTerms)
		if err != nil {
			return empty, err
		}
		terms := new(domain.Terms)
		if err = json.Unmarshal(raw, terms); err != nil {
			return empty, err
		}
		in.Offer.CreditTerms = terms
	}
	now := time.Now().UTC()
	offer, _, err := r.insertDecisionOffer(ctx, q, in, uuid.New(), now, body.BankExplanation)
	if err != nil {
		return empty, err
	}
	if _, err = counteroffer.AddRevision(ctx, q, app, offer, body.BankExplanation, nil); err != nil {
		return empty, err
	}
	if _, err = q.Exec(ctx, updateDecisionCase, app, "AGENT_NEGOTIATION", "COUNTER", nil); err != nil {
		return empty, err
	}
	if _, err = q.Exec(ctx, insertDecisionAudit, uuid.New(), app, cv+1, actor, "COUNTER", `{"to_status":"AGENT_NEGOTIATION"}`); err != nil {
		return empty, err
	}
	event := uuid.New()
	payload, err := publicstate.TermsNegotiation(event, app, cv+1, now)
	if err != nil {
		return empty, err
	}
	if _, err = publicstate.Publish(ctx, q, event, app.String(), cv+1, payload); err != nil {
		return empty, err
	}
	result, err := counteroffer.Get(ctx, q, app)
	if err != nil {
		return empty, err
	}
	stored, err := json.Marshal(result)
	if err != nil {
		return empty, err
	}
	_, err = q.Exec(ctx, saveDecisionKey, actor, route, key, stored, `"`+jsonNumber(result.Review.Version)+`"`, app)
	return result, err
}
func jsonNumber(n int64) string { b, _ := json.Marshal(n); return string(b) }
