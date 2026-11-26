package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	applicationrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
)

func activationBody(t *testing.T, in api.ActivationCommand) string {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func openNeedAssistance(t *testing.T, f assistanceFixture) api.Assistance {
	t.Helper()
	need := assistanceJSON[api.Need](t, callAssistance(t, f.handler, http.MethodPost, needPath, "{}", "client", uuid.New(), "", 201))
	body := fmt.Sprintf(`{"need_id":%q,"expected_need_version":1,"consent_version":1}`, need.NeedId)
	return assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodPost, requestPath, body, "client", uuid.New(), "", 201))
}

func activationInput(a api.Assistance) api.ActivationCommand {
	return api.ActivationCommand{
		AgentId: uuid.New(), AssignmentId: uuid.New(), AssistanceRequestId: a.AssistanceRequestId,
		OrgId: a.OrgId, RequestVersion: a.RequestVersion, Scope: a.Scope,
	}
}

func TestActivateAssistanceGrant(t *testing.T) {
	f := newAssistanceFixture(t)
	a := openNeedAssistance(t, f)
	id := a.AssistanceId.String()
	in := activationInput(a)
	router := accessRouter(f, in.AgentId)
	path := "/internal/client/assistances/" + id + "/activate-grant"
	key := uuid.New()
	body := activationBody(t, in)
	callAssistance(t, router, http.MethodPost, path, body, "bad", key, "", 401)
	callAssistance(t, router, http.MethodPost, path, body, "service", uuid.Nil, "", 400)
	wrongScope := in
	wrongScope.Scope.NeedId = uuid.New()
	callAssistance(t, router, http.MethodPost, path, activationBody(t, wrongScope), "service", key, "", 409)
	wrongOrg := in
	wrongOrg.OrgId = uuid.New()
	callAssistance(t, router, http.MethodPost, path, activationBody(t, wrongOrg), "service", key, "", 404)
	response := callAssistance(t, router, http.MethodPost, path, body, "service", key, "", 200)
	grant := assistanceJSON[api.Grant](t, response)
	if grant.GrantId == uuid.Nil || grant.AgentId != in.AgentId || grant.AssignmentId != in.AssignmentId || grant.Status != api.GrantStatusACTIVE || grant.Scope != in.Scope || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected grant response: %s", response.Body)
	}
	for _, retryKey := range []uuid.UUID{key, uuid.New()} {
		replay := assistanceJSON[api.Grant](t, callAssistance(t, router, http.MethodPost, path, body, "service", retryKey, "", 200))
		if replay.GrantId != grant.GrantId || replay.GrantVersion != grant.GrantVersion {
			t.Fatalf("replay changed grant: %+v", replay)
		}
	}
	conflict := in
	conflict.AssignmentId = uuid.New()
	callAssistance(t, router, http.MethodPost, path, activationBody(t, conflict), "service", key, "", 409)
	callAssistance(t, router, http.MethodPost, path, activationBody(t, conflict), "service", uuid.New(), "", 409)
	payload := readAssistanceEvent(t, f.db, a.AssistanceId, 2).GetAssistanceGrantActivated()
	if payload.GetGrant().GetGrantId() != grant.GrantId.String() || payload.GetAssistance().GetRequestVersion() != 1 {
		t.Fatalf("unexpected activation event: %v", payload)
	}
	check := accessJSON(t, api.AccessCheck{GrantId: grant.GrantId, AssignmentId: in.AssignmentId, Scope: in.Scope})
	callAccess(t, router, id, "service", "agent", check, 200)
	callAssistance(t, f.handler, http.MethodPost, "/client/assistances/"+id+"/cancel", "", "client", uuid.New(), `"1"`, 200)
	callAccess(t, router, id, "service", "agent", check, 404)
	for _, retryKey := range []uuid.UUID{key, uuid.New()} {
		callAssistance(t, router, http.MethodPost, path, body, "service", retryKey, "", 409)
	}
	cancelled := readAssistanceEvent(t, f.db, a.AssistanceId, 3).GetAssistanceRequestCancelled()
	revoked := readAssistanceEvent(t, f.db, a.AssistanceId, 4).GetAssistanceGrantRevoked().GetGrant()
	if cancelled.GetRevokedGrant().GetGrantId() != grant.GrantId.String() || revoked.GetGrantVersion() != 2 || revoked.GetStatus() != pb.GrantStatus_GRANT_STATUS_REVOKED {
		t.Fatalf("unexpected revocation: %v, %v", cancelled, revoked)
	}
}

func TestActivateAssistanceGrantAfterDraftDeletion(t *testing.T) {
	f := newAssistanceFixture(t)
	draft, _ := insertAssistanceDraft(t, f)
	body := fmt.Sprintf(`{"application_id":%q,"expected_application_version":2,"consent_version":1}`, draft)
	a := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodPost, requestPath, body, "client", uuid.New(), "", 201))
	in := activationInput(a)
	handler := accessRouter(f, in.AgentId)
	path := "/internal/client/assistances/" + a.AssistanceId.String() + "/activate-grant"
	key := uuid.New()
	cmd := activationBody(t, in)
	callAssistance(t, handler, http.MethodPost, path, cmd, "service", key, "", 200)
	repo := applicationrepo.New(applicationrepo.Adapt(f.db), testutil.Documents(t))
	if err := repo.Delete(t.Context(), model.DeleteApplicationParams{OrgID: f.org, ApplicationID: draft, ExpectedVersion: 2}); err != nil {
		t.Fatal(err)
	}
	callAssistance(t, handler, http.MethodPost, path, cmd, "service", key, "", 410)
	callAssistance(t, handler, http.MethodPost, path, cmd, "service", uuid.New(), "", 410)
}
