package origination

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	applicationget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/get"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/etag"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
)

func (s *Service) agentApplicationHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	fields := strings.Fields(r.Header.Get("X-Agent-Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		fail(w, r, forbidden)
		return
	}
	p, err := s.users.Verify(r.Context(), fields[1])
	if err != nil || p.Role != roleAgent || p.UserID == uuid.Nil {
		fail(w, r, forbidden)
		return
	}
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if !validAgentApplicationPath(path) {
		fail(w, r, missing)
		return
	}
	id, err := uuid.Parse(path[3])
	if err != nil {
		fail(w, r, missing)
		return
	}
	var in api.AgentApplicationCommand
	var key uuid.UUID
	var expected int64
	if err = readAgentCommand(r, &in, &key, &expected); err != nil {
		fail(w, r, err)
		return
	}
	var out api.AgentApplicationState
	err = pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		l, err := lockLink(r.Context(), tx, id, true)
		if err != nil {
			return err
		}
		if l.agent == nil || *l.agent != p.UserID {
			return missing
		}
		if err = ensureLinkedAuthority(r.Context(), tx, l); err != nil {
			return err
		}
		repo := apprepo.New(apprepo.Adapt(tx), s.store)
		a, err := repo.Get(r.Context(), l.org, l.app)
		if err != nil {
			return err
		}
		if r.Method != http.MethodGet {
			// The ordinary repositories own durable command identities and outboxes.
			// They serialize repeated deliveries; a stale UI version is rejected before
			// a new intent, while the same completed intent may recover its response.
			raw, _ := json.Marshal(in)
			digest := sha256.Sum256(raw)
			var prior bool
			err = tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM idempotency_keys WHERE actor_id=$1 AND idempotency_key=$2 AND application_id=$3)`, p.UserID, key, l.app).Scan(&prior)
			if err != nil {
				return err
			}
			if a.Version != expected && !prior {
				return conflict
			}
			switch in.Action {
			case "SUBMIT":
				a, err = repo.Submit(r.Context(), model.SubmitApplicationParams{ActorType: roleAgent, OrgID: l.org, UserID: p.UserID, ApplicationID: l.app, IdempotencyID: key})
			case "ACCEPT_OFFER":
				if in.OfferId == nil {
					return invalid
				}
				_, err = repo.AcceptOffer(r.Context(), model.AcceptOfferParams{ActorType: roleAgent, OrgID: l.org, UserID: p.UserID, ApplicationID: l.app, OfferID: *in.OfferId, IdempotencyID: key, RequestHash: digest[:]})
			case "DECLINE_OFFER":
				if in.OfferId == nil {
					return invalid
				}
				_, err = repo.DeclineOffer(r.Context(), model.DeclineOfferParams{ActorType: roleAgent, OrgID: l.org, UserID: p.UserID, ApplicationID: l.app, OfferID: *in.OfferId, IdempotencyID: key, RequestHash: digest[:]})
			}
			if err != nil {
				return err
			}
			a, err = repo.Get(r.Context(), l.org, l.app)
			if err != nil {
				return err
			}
		}
		out = agentApplicationState(a)
		out.AssessmentSummary, err = readAgentAssessment(r, tx, l, a)
		if err != nil {
			return err
		}
		return s.attachClientSessionLink(r.Context(), tx, l, p.UserID, &out)
	})
	if err != nil {
		var p problem
		if errors.As(err, &p) {
			fail(w, r, err)
		} else {
			fail(w, r, commandProblem())
		}
		return
	}
	result(w, out)
}

func readAgentAssessment(r *http.Request, tx pgx.Tx, l linked, a model.Application) (*api.AgentAssessmentSummary, error) {
	if r.Method != http.MethodGet || l.generic || !strings.Contains(r.URL.Path, "/partner-cases/") {
		return nil, nil
	}
	switch common.ClientStatus(a.Status) {
	case common.ClientStatusSUBMITTED, common.ClientStatusUNDERREVIEW, common.ClientStatusNEEDSINFO:
		var raw []byte
		if err := tx.QueryRow(r.Context(), "SELECT public_assessment FROM applications WHERE org_id=$1 AND id=$2", l.org, l.app).Scan(&raw); err != nil {
			return nil, err
		}
		return agentAssessmentSummary(raw, a.PendingAction != nil, time.Now()), nil
	default:
		return nil, nil
	}
}

func agentApplicationState(a model.Application) api.AgentApplicationState {
	// Explicit allowlist. Never serialize Application, requirements, company,
	// documents, extracted fields or free-form bank/client text to an agent.
	out := api.AgentApplicationState{ApplicationId: a.ID, Version: a.Version, Status: a.Status, DocumentsUrl: "/cabinet/applications/" + a.ID.String() + "#documents"}
	if a.Offer != nil {
		v := applicationget.ToResponse(a)
		out.Offer = v.Offer
		if out.Offer != nil {
			out.Offer.Explanation = "Условия банка"
		}
	}
	return out
}

// Read an explicit subset of the published assessment. Financial inputs, private
// issues, schedules and risk factors are outside the partner response contract.
func agentAssessmentSummary(raw []byte, pending bool, now time.Time) *api.AgentAssessmentSummary {
	if pending || len(raw) == 0 || string(raw) == "null" {
		return &api.AgentAssessmentSummary{Freshness: "PENDING"}
	}
	var published assessment.PublicResult
	if json.Unmarshal(raw, &published) != nil || published.SchemaVersion != assessment.SchemaVersion ||
		published.AsOf.IsZero() || published.ValidUntil.IsZero() {
		return nil
	}
	status := api.AgentAssessmentSummaryStatus(published.Status)
	if !status.Valid() {
		return nil
	}
	summary := &api.AgentAssessmentSummary{Freshness: "STALE", AsOf: &published.AsOf, ValidUntil: &published.ValidUntil}
	if !published.ValidUntil.After(now) {
		return summary
	}
	summary.Freshness = "CURRENT"
	summary.Status = &status
	var options []api.AgentAssessmentOption
	for _, c := range published.Candidates {
		if !c.ValidUntil.After(now) {
			continue
		}
		options = append(options, api.AgentAssessmentOption{
			ProductName: c.ProductName, ValidUntil: c.ValidUntil, AmountKopecks: c.Schedule.AmountKopecks,
			TermMonths: c.Schedule.TermMonths, RateBps: c.Schedule.RateBPS, PaymentKopecks: c.Schedule.PaymentKopecks,
		})
	}
	if len(options) > 0 {
		summary.Options = &options
	}
	return summary
}

func commandProblem() error {
	// Only stable public errors leave the internal command endpoint.
	return problem{409, "APPLICATION_ACTION_CONFLICT"}
}

func ensureLinkedAuthority(ctx context.Context, tx pgx.Tx, l linked) error {
	var err error
	var authority *uuid.UUID
	if err = tx.QueryRow(ctx, `SELECT representation_id FROM partner_applications WHERE application_id=$1 UNION ALL SELECT representation_id FROM client_assistances WHERE id=$2`, l.app, l.help).Scan(&authority); err != nil {
		return err
	}
	if authority == nil {
		var inn string
		if err = tx.QueryRow(ctx, `SELECT inn FROM companies WHERE org_id=$1`, l.org).Scan(&inn); err != nil {
			return err
		}
		a, err := resolveRepresentation(ctx, tx, api.AgentRepresentationLookup{PartnerId: l.partner, CaseId: l.caseID, Inn: inn})
		if err != nil {
			return err
		}
		authority = &a.Id
		if _, err = tx.Exec(ctx, `UPDATE partner_applications SET representation_id=$2 WHERE application_id=$1`, l.app, a.Id); err != nil {
			return err
		}
	}
	if err = lockRepresentation(ctx, tx, *authority, l.org, l.partner, l.caseID); err != nil {
		return err
	}

	return nil
}

func readAgentCommand(r *http.Request, in *api.AgentApplicationCommand, key *uuid.UUID, expected *int64) error {
	var err error
	if r.Method != http.MethodGet {
		*key, err = uuid.Parse(r.Header.Get("Idempotency-Key"))
		if err != nil || *key == uuid.Nil || readJSON(r, in) != nil {
			return invalid
		}
		*expected, err = etag.ParseIfMatch(r.Header.Get("If-Match"))
		if err != nil {
			return invalid
		}
		if in.Action != "SUBMIT" && in.Action != "ACCEPT_OFFER" && in.Action != "DECLINE_OFFER" {
			return invalid
		}
	}

	return nil
}

func validAgentApplicationPath(path []string) bool {
	return len(path) == 5 || len(path) == 6 && path[2] == "assistances" && path[4] == "workspace"
}
