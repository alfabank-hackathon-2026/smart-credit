package clientservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/agentidentity"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func activationJobFixture() model.ActivationJob {
	a := assignmentFixture()
	a.Status, a.RequestVersion = domain.StatusPendingActivation, 7
	a.GrantID, a.GrantVersion = nil, nil
	return model.ActivationJob{Assignment: a, Key: uuid.New()}
}

func activationGrant(job model.ActivationJob) api.Grant {
	a := job.Assignment
	return api.Grant{
		GrantId: uuid.New(), GrantVersion: 1, AssistanceId: a.AssistanceID,
		AssistanceRequestId: a.RequestID, AssignmentId: a.ID, AgentId: a.AgentID, OrgId: a.OrgID,
		Scope:  api.Scope{NeedId: a.Scope.NeedID, ApplicationId: a.Scope.ApplicationID},
		Status: api.GrantStatusACTIVE, ActivatedAt: time.Now().UTC(),
	}
}

func TestActivateHTTPContractAndStableKey(t *testing.T) {
	job := activationJobFixture()
	grant := activationGrant(job)
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/client/assistances/"+job.Assignment.AssistanceID.String()+"/activate-grant" ||
			r.Header.Get("Authorization") != "Bearer service-fixture" || r.Header.Get("X-Agent-Authorization") != "" ||
			r.Header.Get("Idempotency-Key") != job.Key.String() || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		var command api.ActivationCommand
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil {
			t.Error(err)
		}
		a := job.Assignment
		if command.AgentId != a.AgentID || command.AssignmentId != a.ID || command.AssistanceRequestId != a.RequestID ||
			command.OrgId != a.OrgID || command.RequestVersion != a.RequestVersion || command.Scope.NeedId != a.Scope.NeedID ||
			*command.Scope.ApplicationId != *a.Scope.ApplicationID {
			t.Errorf("command=%+v", command)
		}
		encoded, _ := json.Marshal(command)
		bodies = append(bodies, string(encoded))
		httpjson.Write(w, http.StatusOK, grant)
	}))
	defer server.Close()
	client := New(server.URL, time.Second, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service-fixture", nil }})
	// Even if a user token is present in context, this remains a background service command.
	ctx := agentidentity.WithVerifiedToken(t.Context(), job.Assignment.AgentID, "user-token-must-not-be-forwarded")
	for range 2 {
		result, err := client.Activate(ctx, job)
		if err != nil || result.ID != grant.GrantId || result.Version != grant.GrantVersion {
			t.Fatalf("%+v %v", result, err)
		}
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Fatalf("bodies=%v", bodies)
	}
}

func TestActivateRejectsInvalidGrantHTTP(t *testing.T) {
	job := activationJobFixture()
	for _, tc := range []struct {
		name   string
		change func(*api.Grant)
	}{
		{"grant id", func(g *api.Grant) { g.GrantId = uuid.Nil }},
		{"version", func(g *api.Grant) { g.GrantVersion = 0 }},
		{"assignment", func(g *api.Grant) { g.AssignmentId = uuid.New() }},
		{"agent", func(g *api.Grant) { g.AgentId = uuid.New() }},
		{"assistance", func(g *api.Grant) { g.AssistanceId = uuid.New() }},
		{"request", func(g *api.Grant) { g.AssistanceRequestId = uuid.New() }},
		{"org", func(g *api.Grant) { g.OrgId = uuid.New() }},
		{"need", func(g *api.Grant) { g.Scope.NeedId = uuid.New() }},
		{"application", func(g *api.Grant) { id := uuid.New(); g.Scope.ApplicationId = &id }},
		{"missing application", func(g *api.Grant) { g.Scope.ApplicationId = nil }},
		{"revoked", func(g *api.Grant) { g.Status = api.GrantStatusREVOKED }},
		{"time", func(g *api.Grant) { g.ActivatedAt = time.Time{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := activationGrant(job)
			tc.change(&grant)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { httpjson.Write(w, 200, grant) }))
			defer server.Close()
			client := New(server.URL, time.Second, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service", nil }})
			if _, err := client.Activate(t.Context(), job); !errors.Is(err, domain.ErrInvalidGrant) {
				t.Fatal(err)
			}
		})
	}
}

func TestActivateHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		status       int
		code, reason string
		retry        bool
	}{
		{503, "SERVICE_UNAVAILABLE", "", true},
		{500, "INTERNAL_ERROR", "", true},
		{429, "RATE_LIMITED", "", true},
		{409, "REQUEST_CLOSED", "REQUEST_CLOSED", false},
		{409, "SCOPE_CHANGED", "SCOPE_CHANGED", false},
		{410, "RESULT_DELETED", "DRAFT_DELETED", false},
		{409, "VERSION_CONFLICT", "", false},
		{409, "ASSIGNMENT_STATE_CONFLICT", "", false},
		{404, "NOT_FOUND", "", false},
		{401, "UNAUTHORIZED", "", false},
		{403, "FORBIDDEN", "", false},
		{400, "BAD_REQUEST", "", false},
		{422, "INVALID_ACTIVATION", "", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"status":%d,"code":%q,"title":"test","type":"about:blank","trace_id":"test"}`, tc.status, tc.code)
			}))
			defer server.Close()
			client := New(server.URL, time.Second, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service", nil }})
			_, err := client.Activate(t.Context(), activationJobFixture())
			if tc.retry {
				if !errors.Is(err, domain.ErrActivationUnavailable) {
					t.Fatal(err)
				}
				return
			}
			var refusal *model.ActivationRefusal
			if !errors.As(err, &refusal) || refusal.Code != tc.code || refusal.Reason != tc.reason {
				t.Fatalf("%+v %v", refusal, err)
			}
		})
	}
}

func TestActivateMalformedHTTP(t *testing.T) {
	job := activationJobFixture()
	job.Assignment.Scope.ApplicationID = nil
	grant := activationGrant(job)
	encoded, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		"null", string(encoded) + `{}`, strings.Repeat(" ", 65537),
		strings.Replace(string(encoded), `"scope":{`, `"scope":{"application_id":null,`, 1),
		strings.Replace(string(encoded), `"grant_id":`, `"extra":1,"grant_id":`, 1),
	} {
		t.Run(fmt.Sprint(len(body)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			client := New(server.URL, time.Second, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service", nil }})
			if _, err := client.Activate(t.Context(), job); !errors.Is(err, domain.ErrInvalidGrant) {
				t.Fatal(err)
			}
		})
	}
}

func TestActivateDeadlineAndServiceIdentity(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	client := New(server.URL, 20*time.Millisecond, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service", nil }})
	if _, err := client.Activate(context.Background(), activationJobFixture()); !errors.Is(err, domain.ErrActivationUnavailable) {
		t.Fatal(err)
	}
	for _, identity := range []ServiceIdentity{nil, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "", errors.New("key unavailable") }}} {
		client = New(server.URL, time.Second, identity)
		if _, err := client.Activate(t.Context(), activationJobFixture()); !errors.Is(err, domain.ErrActivationUnavailable) {
			t.Fatal(err)
		}
	}
}

func TestActivateTimeoutReadingGrant(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	client := New(server.URL, 100*time.Millisecond, &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service", nil }})
	if _, err := client.Activate(t.Context(), activationJobFixture()); !errors.Is(err, domain.ErrActivationUnavailable) {
		t.Fatal(err)
	}
}
