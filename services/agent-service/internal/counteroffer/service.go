// Package counteroffer owns the agency projection and live employee fence.
// Grant authorisation belongs exclusively to client-service.
package counteroffer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	generated "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated/counteroffer"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
)

type Service struct {
	DB        *pgxpool.Pool
	sign      *partneridentity.Signer
	verify    *partneridentity.Verifier
	clientURL string
	client    *http.Client
}

func New(db *pgxpool.Pool, sign *partneridentity.Signer, verify *partneridentity.Verifier, url string, timeout time.Duration) *Service {
	return &Service{DB: db, sign: sign, verify: verify, clientURL: strings.TrimRight(url, "/"), client: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type failure struct {
	status int
	code   string
}

func (e failure) Error() string { return e.code }

var (
	missing      = failure{404, "NOT_FOUND"}
	invalid      = failure{400, "INVALID_REQUEST"}
	unavailable  = failure{503, "COUNTEROFFER_ACCESS_UNAVAILABLE"}
	revoked      = failure{403, "COUNTEROFFER_ACCESS_REVOKED"}
	idemConflict = failure{409, "IDEMPOTENCY_CONFLICT"}
)

type linkedCase struct {
	ID, Partner, Application uuid.UUID
	Agent                    *uuid.UUID
	Link                     partner.CaseLink
	Status                   string
	AccessRevision           int64
}

// Lock real membership/activity rows, then the case. Reassignment already takes
// this case lock. Database employee triggers take the same case lock before
// committing, including when an agents row was absent during the live check.
func (s *Service) lock(ctx context.Context, tx pgx.Tx, id, actor uuid.UUID, internal bool) (linkedCase, error) {
	var c linkedCase
	if !internal {
		var agency uuid.UUID
		if err := tx.QueryRow(ctx, "SELECT partner_id FROM settlement_members WHERE agent_id=$1 AND active FOR SHARE", actor).Scan(&agency); err != nil {
			return c, notFound(err)
		}
		var active bool
		err := tx.QueryRow(ctx, "SELECT is_active FROM agents WHERE id=$1 FOR SHARE", actor).Scan(&active)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return c, err
		}
		if err == nil && !active {
			return c, missing
		}
		c.Partner = agency
	}
	var link *partner.CaseLink
	err := tx.QueryRow(ctx, `SELECT id,partner_id,assignee,status,link,access_revision FROM partner_cases
 WHERE id=$1 AND ($2 OR partner_id=$3) FOR UPDATE`, id, internal, c.Partner).Scan(&c.ID, &c.Partner, &c.Agent, &c.Status, &link, &c.AccessRevision)
	if err != nil {
		return c, notFound(err)
	}
	if link == nil || link.ApplicationId == uuid.Nil {
		return c, missing
	}
	c.Link = *link
	c.Application = link.ApplicationId
	if !internal && (c.Status != "LINKED" || c.Agent == nil || *c.Agent != actor) {
		return c, missing
	}
	if !internal {
		// An agents row may have been inserted while we waited for the case.
		// Its trigger must obtain this case lock before commit. Re-read now to
		// distinguish an already committed deactivation from a later mutation.
		var active bool
		if err = tx.QueryRow(ctx, "SELECT NOT EXISTS(SELECT 1 FROM agents WHERE id=$1 AND NOT is_active)", actor).Scan(&active); err != nil {
			return c, err
		}
		if !active {
			return c, missing
		}
	}
	return c, nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	return err
}

func (s *Service) Wrap(next http.Handler, verifier auth.Verifier) http.Handler {
	handler := generated.HandlerWithOptions(s, generated.ChiServerOptions{ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) { writeError(w, invalid) }})
	public := auth.RequireAgent(verifier, handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		isPublic := len(p) >= 4 && p[0] == "agent" && p[1] == "partner-cases" && p[3] == "counteroffer-review"
		isInternal := len(p) >= 5 && p[0] == "internal" && p[1] == "agent" && p[2] == "partner-cases" && p[4] == "counteroffer-review"
		if !isPublic && !isInternal {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if isPublic {
			public.ServeHTTP(w, r)
			return
		}
		token := strings.Fields(r.Header.Get("Authorization"))
		if len(token) != 2 || !strings.EqualFold(token[0], "Bearer") || !s.verify.Verify(token[1]) {
			writeError(w, failure{401, "UNAUTHORIZED"})
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func writeError(w http.ResponseWriter, err error) {
	var f failure
	if errors.As(err, &f) {
		httpjson.Problem(w, f.status, f.code)
		return
	}
	// SQL and upstream bodies can include private values: never log their text.
	slog.Error("counteroffer request failed", "error_type", fmt.Sprintf("%T", err))
	httpjson.Problem(w, 503, "COUNTEROFFER_ACCESS_UNAVAILABLE")
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Service) GetAgentCounterofferReview(w http.ResponseWriter, r *http.Request, id common.Id) {
	actor, _ := auth.AgentID(r.Context())
	var review partner.CounterofferReview
	err := pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		c, err := s.lock(r.Context(), tx, id, actor, false)
		if err != nil {
			return err
		}
		if _, err = s.access(r.Context(), c, actor); err != nil {
			return err
		}
		review, err = loadReview(r.Context(), tx, c, actor)
		if err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), "SELECT receipt FROM counteroffer_receipts WHERE case_id=$1 ORDER BY receipt->>'decided_at',decision_id", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		seen := map[uuid.UUID]bool{}
		for _, d := range review.Decisions {
			seen[d.DecisionId] = true
		}
		for rows.Next() {
			var d partner.CounterofferDecision
			if err = rows.Scan(&d); err != nil {
				return err
			}
			if !seen[d.DecisionId] {
				review.Decisions = append(review.Decisions, d)
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		// Check again immediately before returning the financial snapshot.
		_, err = s.access(r.Context(), c, actor)
		return err
	})
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf("\"%d\"", review.Version))
	respond(w, 200, review)
}

func loadReview(ctx context.Context, tx pgx.Tx, c linkedCase, actor uuid.UUID) (partner.CounterofferReview, error) {
	var review *partner.CounterofferReview
	if err := tx.QueryRow(ctx, "SELECT review FROM counteroffer_reviews WHERE case_id=$1", c.ID).Scan(&review); err != nil {
		return partner.CounterofferReview{}, notFound(err)
	}
	if review == nil || review.Route.Recipient != "ASSIGNED_AGENT" || review.Route.AssignedAgentId == nil || *review.Route.AssignedAgentId != actor {
		return partner.CounterofferReview{}, missing
	}
	return *review, nil
}

func parseDecision(raw []byte) (partner.CounterofferDecisionInput, error) {
	var d partner.CounterofferDecisionInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&d) != nil || d.NegotiationId == uuid.Nil || d.ProposalVersion < 1 || !d.Action.Valid() {
		return d, invalid
	}
	if d.Comment != nil && (utf8.RuneCountInString(*d.Comment) > 1000 || strings.TrimSpace(*d.Comment) == "" || strings.ContainsRune(*d.Comment, '\x00')) {
		return d, invalid
	}
	if d.Action == "REQUEST_CHANGES" && d.Comment == nil {
		return d, invalid
	}
	return d, nil
}

func (s *Service) SubmitAgentCounterofferDecision(w http.ResponseWriter, r *http.Request, id common.Id, p generated.SubmitAgentCounterofferDecisionParams) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		writeError(w, invalid)
		return
	}
	input, err := parseDecision(raw)
	if err != nil {
		writeError(w, err)
		return
	}
	expected, e := strconv.ParseInt(strings.Trim(p.IfMatch, "\""), 10, 64)
	if e != nil || expected < 1 || p.IfMatch != fmt.Sprintf("\"%d\"", expected) || p.IdempotencyKey == uuid.Nil {
		writeError(w, invalid)
		return
	}
	actor, _ := auth.AgentID(r.Context())
	digest := sha256.Sum256(append([]byte(p.IfMatch+"\n"), raw...))
	var receipt partner.CounterofferDecision
	err = pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		ctx := r.Context()
		c, err := s.lock(ctx, tx, id, actor, false)
		if err != nil {
			return err
		}
		access, err := s.access(ctx, c, actor)
		if err != nil {
			return err
		}
		view, err := loadReview(ctx, tx, c, actor)
		if err != nil {
			return err
		}
		var stored []byte
		err = tx.QueryRow(ctx, "SELECT digest,receipt FROM counteroffer_receipts WHERE case_id=$1 AND actor_id=$2 AND command_key=$3", id, actor, p.IdempotencyKey).Scan(&stored, &receipt)
		if err == nil {
			if !bytes.Equal(stored, digest[:]) {
				return idemConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		command := partner.InternalCounterofferDecision{Decision: input, Identity: partner.CounterofferAgentIdentity{
			AgentId: actor, PartnerId: c.Partner, AssignmentId: c.Link.AssignmentId, AccessRevision: access.AccessRevision, GrantId: *access.GrantId, GrantVersion: *access.GrantVersion,
		}}
		// Client owns preconditions and the durable command. Always send the same key
		// after an ambiguous HTTP/SQL failure; its receipt restores decision_id even
		// when the bank has already advanced the review in the meantime.
		if err = s.remote(ctx, http.MethodPost, id, "decisions", command, p.IdempotencyKey.String(), p.IfMatch, &receipt, 202); err != nil {
			return err
		}
		if !validReceipt(receipt, input, actor) {
			return unavailable
		}
		// The bank result may arrive between a lost upstream response and this
		// retry. Recover its terminal receipt instead of inserting stale PENDING.
		for _, d := range view.Decisions {
			if d.DecisionId == receipt.DecisionId {
				if !validReceipt(d, input, actor) || !d.DecidedAt.Equal(receipt.DecidedAt) {
					return unavailable
				}
				if receipt.Result == partner.CounterofferDecisionResultPENDING || d.Result != partner.CounterofferDecisionResultPENDING {
					receipt = d
				}
				break
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO counteroffer_receipts(case_id,actor_id,command_key,digest,decision_id,receipt) VALUES($1,$2,$3,$4,$5,$6)`, id, actor, p.IdempotencyKey, digest[:], receipt.DecisionId, receipt)
		if err != nil {
			return err
		}
		_, err = s.access(ctx, c, actor)
		return err
	})
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, 202, receipt)
}

func validReceipt(d partner.CounterofferDecision, input partner.CounterofferDecisionInput, actor uuid.UUID) bool {
	return d.DecisionId != uuid.Nil && d.AgentId == actor && d.NegotiationId == input.NegotiationId && d.ProposalVersion == input.ProposalVersion && d.Action == input.Action && sameComment(d.Comment, input.Comment) && !d.DecidedAt.IsZero() && d.Result.Valid() && (d.FinalOfferId == nil || d.Result == "APPLIED" && d.Action == "APPROVE")
}

func sameComment(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func (s *Service) access(ctx context.Context, c linkedCase, actor uuid.UUID) (partner.CounterofferAccess, error) {
	var a partner.CounterofferAccess
	if err := s.remote(ctx, http.MethodGet, c.ID, "access", nil, "", "", &a, 200); err != nil {
		return a, err
	}
	if a.CaseId != c.ID || a.ApplicationId != c.Application || a.PartnerId != c.Partner || a.CheckedAt.IsZero() || a.AccessRevision != c.AccessRevision {
		return a, unavailable
	}
	if !a.Active {
		if a.BlockReason == nil || !a.BlockReason.Valid() {
			return a, unavailable
		}
		return a, revoked
	}
	if a.BlockReason != nil || a.AssignedAgentId == nil || *a.AssignedAgentId != actor || a.AssignmentId == nil || *a.AssignmentId != c.Link.AssignmentId || a.GrantId == nil || *a.GrantId == uuid.Nil || a.GrantVersion == nil || *a.GrantVersion < 1 {
		return a, unavailable
	}
	return a, nil
}

func (s *Service) remote(ctx context.Context, method string, id uuid.UUID, suffix string, body any, key, etag string, out any, want int) error {
	token, err := s.sign.Token()
	if err != nil {
		return unavailable
	}
	var raw []byte
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.clientURL+"/internal/client/partner-cases/"+id.String()+"/counteroffer-review/"+suffix, bytes.NewReader(raw))
	if err != nil {
		return unavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Cache-Control", "no-store")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", etag)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		var problem common.Problem
		_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&problem)
		// Only contract errors, never upstream content or a local authorisation fallback.
		codes := map[string]int{"NOT_FOUND": 404, "COUNTEROFFER_ACCESS_REVOKED": 403, "COUNTEROFFER_VERSION_CONFLICT": 409, "COUNTEROFFER_STATE_CONFLICT": 409, "IDEMPOTENCY_CONFLICT": 409, "COUNTEROFFER_EXPIRED": 410, "INVALID_REQUEST": 400, "INVALID_COUNTEROFFER": 422}
		if status, ok := codes[problem.Code]; ok && status == res.StatusCode {
			return failure{status, problem.Code}
		}
		return unavailable
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 512<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil {
		return unavailable
	}
	if dec.Decode(new(any)) != io.EOF {
		return unavailable
	}
	return nil
}
