package httpapi

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	generated "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/assistance"
)

const assistanceListPath = "/client/assistances"

func TestClientAssistanceListPageAndOwnership(t *testing.T) {
	f := newAssistanceFixture(t)
	page := func(query, token string) generated.ClientAssistancePage {
		t.Helper()
		response := callAssistance(t, f.handler, http.MethodGet, assistanceListPath+query, "", token, uuid.Nil, "", 200)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("private assistance list must not be cached")
		}
		return assistanceJSON[generated.ClientAssistancePage](t, response)
	}
	a := openNeedAssistance(t, f)
	b := openNeedAssistance(t, f)
	// Force the same creation timestamp to exercise the UUID tiebreaker.
	if _, err := f.db.Exec(t.Context(), "UPDATE client_assistances SET created_at='2025-01-01' WHERE org_id=$1", f.org); err != nil {
		t.Fatal(err)
	}
	ids := []string{a.AssistanceId.String(), b.AssistanceId.String()}
	slices.Sort(ids)
	first := page("?limit=1", "client")
	if len(first.Items) != 1 || first.Items[0].AssistanceId.String() != ids[1] || first.NextCursor == nil {
		t.Fatalf("unexpected first page: %+v", first)
	}
	// A newly created request must not shift or repeat results on the next page.
	openNeedAssistance(t, f)
	second := page("?limit=1&cursor="+*first.NextCursor, "client")
	if len(second.Items) != 1 || second.Items[0].AssistanceId.String() != ids[0] || second.NextCursor != nil {
		t.Fatalf("unexpected second page: %+v", second)
	}
	other := page("", "other")
	if other.Items == nil || len(other.Items) != 0 || other.NextCursor != nil {
		t.Fatalf("another organization did not get an empty array: %+v", other)
	}
	callAssistance(t, f.handler, http.MethodGet, assistanceListPath+"?cursor="+*first.NextCursor, "", "other", uuid.Nil, "", 400)
	callAssistance(t, f.handler, http.MethodGet, assistanceListPath, "", "agent", uuid.Nil, "", 403)
	callAssistance(t, f.handler, http.MethodGet, assistanceListPath, "", "", uuid.Nil, "", 401)
	for _, query := range []string{"limit=0", "limit=101", "limit=bad", "cursor=hello", "application_id=bad"} {
		callAssistance(t, f.handler, http.MethodGet, assistanceListPath+"?"+query, "", "client", uuid.Nil, "", 400)
	}
}

func TestClientAssistanceListForDraftIncludesClosedRequests(t *testing.T) {
	f := newAssistanceFixture(t)
	openNeedAssistance(t, f)
	draft, _ := insertAssistanceDraft(t, f)
	body := fmt.Sprintf(`{"application_id":%q,"expected_application_version":2,"consent_version":1}`, draft)
	first := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodPost, requestPath, body, "client", uuid.New(), "", 201))
	callAssistance(t, f.handler, http.MethodPost, assistanceListPath+"/"+first.AssistanceId.String()+"/cancel", "", "client", uuid.New(), `"1"`, 200)
	current := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodPost, requestPath, body, "client", uuid.New(), "", 201))
	query := assistanceListPath + "?application_id=" + draft.String()
	page := assistanceJSON[generated.ClientAssistancePage](t, callAssistance(t, f.handler, http.MethodGet, query, "", "client", uuid.Nil, "", 200))
	if len(page.Items) != 2 || page.Items[0].AssistanceId != current.AssistanceId || page.Items[0].Lifecycle != api.AssistanceLifecycleOPEN ||
		page.Items[1].AssistanceId != first.AssistanceId || page.Items[1].Lifecycle != api.AssistanceLifecycleCLOSED {
		t.Fatalf("unexpected assistance history: %+v", page)
	}
	other := assistanceJSON[generated.ClientAssistancePage](t, callAssistance(t, f.handler, http.MethodGet, query, "", "other", uuid.Nil, "", 200))
	if len(other.Items) != 0 {
		t.Fatalf("application filter returned another organization's requests: %+v", other)
	}
}
