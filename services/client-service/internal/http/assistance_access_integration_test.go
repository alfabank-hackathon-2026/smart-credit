package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	assistancehandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	assistancerepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	useassistance "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/assistance"
)

type accessServiceIdentity struct{}

func (accessServiceIdentity) Verify(token string) error {
	switch token {
	case "service":
		return nil
	case "unavailable":
		return domain.ErrIdentityUnavailable
	default:
		return errors.New("invalid service token")
	}
}

type accessUserIdentity map[string]model.Principal

func (v accessUserIdentity) Verify(_ context.Context, token string) (model.Principal, error) {
	if principal, ok := v[token]; ok {
		return principal, nil
	}
	return model.Principal{}, errors.New("invalid user token")
}

func accessRouter(f assistanceFixture, agent uuid.UUID) http.Handler {
	identity := accessUserIdentity{
		"agent": {UserID: agent, Role: "AGENT"},
		"other": {UserID: uuid.New(), Role: "AGENT"},
		"staff": {UserID: uuid.New(), Role: "ANALYST"},
	}
	return New(Params{
		Verifier: identity,
		AssistanceAccess: assistancehandler.NewAccess(
			useassistance.NewAccessChecker(assistancerepo.New(f.db)), accessServiceIdentity{}, identity,
		),
	})
}

func insertAccessGrant(t *testing.T, f assistanceFixture, assistance api.Assistance, agent uuid.UUID) api.AccessCheck {
	t.Helper()
	input := api.AccessCheck{AssignmentId: uuid.New(), GrantId: uuid.New(), Scope: assistance.Scope}
	_, err := f.db.Exec(t.Context(), `INSERT INTO client_assistance_grants
		(id,assistance_id,assignment_id,agent_id,org_id,need_id,application_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		input.GrantId, assistance.AssistanceId, input.AssignmentId, agent, f.org, input.Scope.NeedId, input.Scope.ApplicationId)
	if err != nil {
		t.Fatal(err)
	}
	return input
}

func accessJSON(t *testing.T, input api.AccessCheck) string {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func callAccess(t *testing.T, handler http.Handler, id, service, actor, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/internal/client/assistances/"+id+"/check-access", strings.NewReader(body))
	if service != "" {
		r.Header.Set("Authorization", "Bearer "+service)
	}
	if actor != "" {
		r.Header.Set("X-Agent-Authorization", "Bearer "+actor)
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, r)
	if resp.Code != status || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got status %d and headers %v, want %d with no-store: %s", resp.Code, resp.Header(), status, resp.Body)
	}
	return resp
}

func TestAssistanceCheckAccess(t *testing.T) {
	f := newAssistanceFixture(t)
	need := assistanceJSON[api.Need](t, callAssistance(t, f.handler, "POST", needPath, "{}", "client", uuid.New(), "", 201))
	body := fmt.Sprintf(`{"need_id":%q,"expected_need_version":1,"consent_version":1}`, need.NeedId)
	a := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, "POST", requestPath, body, "client", uuid.New(), "", 201))
	agent := uuid.New()
	router := accessRouter(f, agent)
	id := a.AssistanceId.String()
	input := insertAccessGrant(t, f, a, agent)
	valid := accessJSON(t, input)

	resp := callAccess(t, router, id, "service", "agent", valid, 200)
	decision := assistanceJSON[api.AccessDecision](t, resp)
	g := decision.Grant
	if g.Status != api.GrantStatusACTIVE || g.GrantId != input.GrantId || g.GrantVersion != 1 ||
		g.AgentId != agent || g.OrgId != f.org || g.AssistanceRequestId != a.AssistanceRequestId ||
		g.AssistanceId != a.AssistanceId || g.AssignmentId != input.AssignmentId || g.Scope != input.Scope ||
		g.ActivatedAt.IsZero() || decision.CheckedAt.Before(g.ActivatedAt) {
		t.Fatalf("unexpected access decision: %s", resp.Body)
	}

	for _, tc := range []struct {
		name, id, service, actor, body string
		status                         int
	}{
		{"missing service", id, "", "agent", valid, 400},
		{"missing agent", id, "service", "", valid, 400},
		{"bad path UUID", "bad", "service", "agent", valid, 400},
		{"swapped tokens", id, "agent", "service", valid, 401},
		{"invalid agent", id, "service", "bad", valid, 401},
		{"wrong role", id, "service", "staff", valid, 403},
		{"wrong agent", id, "service", "other", valid, 404},
		{"wrong assistance", uuid.NewString(), "service", "agent", valid, 404},
		{"wrong assignment", id, "service", "agent", strings.Replace(valid, input.AssignmentId.String(), uuid.NewString(), 1), 404},
		{"wrong grant", id, "service", "agent", strings.Replace(valid, input.GrantId.String(), uuid.NewString(), 1), 404},
		{"wrong need", id, "service", "agent", strings.Replace(valid, need.NeedId.String(), uuid.NewString(), 1), 404},
		{"missing IDs", id, "service", "agent", "{}", 422},
		{"null application", id, "service", "agent", strings.Replace(valid, `"need_id"`, `"application_id":null,"need_id"`, 1), 422},
		{"identity unavailable", id, "unavailable", "agent", valid, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			callAccess(t, router, tc.id, tc.service, tc.actor, tc.body, tc.status)
		})
	}

	if _, err := f.db.Exec(t.Context(), "UPDATE client_assistance_grants SET revoked_at=now() WHERE id=$1", input.GrantId); err != nil {
		t.Fatal(err)
	}
	callAccess(t, router, id, "service", "agent", valid, 404)
	replacement := accessJSON(t, insertAccessGrant(t, f, a, agent))
	callAccess(t, router, id, "service", "agent", replacement, 200)
	callAssistance(t, f.handler, "POST", "/client/assistances/"+id+"/cancel", "", "client", uuid.New(), `"1"`, 200)
	callAccess(t, router, id, "service", "agent", replacement, 404)
}

func TestAssistanceCheckAccessApplicationScope(t *testing.T) {
	f := newAssistanceFixture(t)
	draft, _ := insertAssistanceDraft(t, f)
	body := fmt.Sprintf(`{"application_id":%q,"expected_application_version":2,"consent_version":1}`, draft)
	a := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, "POST", requestPath, body, "client", uuid.New(), "", 201))
	agent := uuid.New()
	router := accessRouter(f, agent)
	id := a.AssistanceId.String()
	input := insertAccessGrant(t, f, a, agent)
	valid := accessJSON(t, input)
	resp := callAccess(t, router, id, "service", "agent", valid, 200)
	got := assistanceJSON[api.AccessDecision](t, resp).Grant.Scope.ApplicationId
	if got == nil || *got != draft {
		t.Fatalf("got application %v, want %s", got, draft)
	}
	input.Scope.ApplicationId = nil
	callAccess(t, router, id, "service", "agent", accessJSON(t, input), 404)
	if _, err := f.db.Exec(t.Context(), `UPDATE applications SET status='SUBMITTED',
		requested_term_months=12, submitted_at=now(), client_event_version=1,
		pending_action='CANCEL_PENDING', pending_since=now() WHERE id=$1`, draft); err != nil {
		t.Fatal(err)
	}
	callAccess(t, router, id, "service", "agent", valid, 404)
	if _, err := f.db.Exec(t.Context(), `UPDATE applications SET status='DISBURSED',
		pending_action=NULL, pending_since=NULL WHERE id=$1`, draft); err != nil {
		t.Fatal(err)
	}
	callAccess(t, router, id, "service", "agent", valid, 404)
}
