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
)

func assignmentFixture() domain.Assignment {
	grantID, version := uuid.New(), int64(1)
	appID := uuid.New()

	return domain.Assignment{
		ID: uuid.New(), AssistanceID: uuid.New(), RequestID: uuid.New(), AgentID: uuid.New(), OrgID: uuid.New(),
		Scope: domain.Scope{NeedID: uuid.New(), ApplicationID: &appID}, Status: "ACTIVE",
		GrantID: &grantID, GrantVersion: &version,
	}
}

func decisionFixture(assignment domain.Assignment) api.AccessDecision {
	return api.AccessDecision{
		CheckedAt: time.Now().UTC(),
		Grant: api.Grant{
			AssignmentId: assignment.ID, AssistanceId: assignment.AssistanceID,
			AssistanceRequestId: assignment.RequestID, AgentId: assignment.AgentID, OrgId: assignment.OrgID,
			GrantId: *assignment.GrantID, GrantVersion: 2, Status: api.GrantStatusACTIVE,
			Scope:       api.Scope{NeedId: assignment.Scope.NeedID, ApplicationId: assignment.Scope.ApplicationID},
			ActivatedAt: time.Now().UTC().Add(-time.Minute),
		},
	}
}

func TestCheckAccessHTTPContractAndNoCache(t *testing.T) {
	assignment := assignmentFixture()
	calls := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/internal/client/assistances/"+assignment.AssistanceID.String()+"/check-access" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}

		if r.Header.Get("Authorization") != "Bearer service-fixture" ||
			r.Header.Get("X-Agent-Authorization") != "Bearer agent-fixture" ||
			r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("missing service or agent identity")
		}

		var body api.AccessCheck
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.AssignmentId != assignment.ID ||
			body.GrantId != *assignment.GrantID || body.Scope.NeedId != assignment.Scope.NeedID ||
			body.Scope.ApplicationId == nil || *body.Scope.ApplicationId != *assignment.Scope.ApplicationID {
			t.Errorf("body=%+v err=%v", body, err)
		}

		if calls == 1 {
			httpjson.Write(w, 200, decisionFixture(assignment))
		} else {
			httpjson.Problem(w, 404, "ACCESS_DENIED")
		}
	}))
	defer remote.Close()
	identity := &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service-fixture", nil }}
	client := New(remote.URL, time.Second, identity)
	ctx := agentidentity.WithVerifiedToken(t.Context(), assignment.AgentID, "agent-fixture")
	version, err := client.CheckAccess(ctx, assignment)
	if err != nil || version != 2 {
		t.Fatalf("version=%d err=%v", version, err)
	}

	if _, err := client.CheckAccess(ctx, assignment); !errors.Is(err, domain.ErrAssignmentNotFound) || calls != 2 {
		t.Fatalf("revocation was cached: calls=%d err=%v", calls, err)
	}
}

func TestAccessDecisionRejectsMismatchesAndInvalidBodies(t *testing.T) {
	assignment := assignmentFixture()
	cases := []struct {
		name   string
		change func(*api.AccessDecision)
	}{
		{"assignment", func(d *api.AccessDecision) { d.Grant.AssignmentId = uuid.New() }},
		{"agent", func(d *api.AccessDecision) { d.Grant.AgentId = uuid.New() }},
		{"assistance", func(d *api.AccessDecision) { d.Grant.AssistanceId = uuid.New() }},
		{"request", func(d *api.AccessDecision) { d.Grant.AssistanceRequestId = uuid.New() }},
		{"organization", func(d *api.AccessDecision) { d.Grant.OrgId = uuid.New() }},
		{"grant", func(d *api.AccessDecision) { d.Grant.GrantId = uuid.New() }},
		{"version", func(d *api.AccessDecision) { d.Grant.GrantVersion = 0 }},
		{"revoked", func(d *api.AccessDecision) { d.Grant.Status = api.GrantStatusREVOKED }},
		{"need", func(d *api.AccessDecision) { d.Grant.Scope.NeedId = uuid.New() }},
		{"missing application", func(d *api.AccessDecision) { d.Grant.Scope.ApplicationId = nil }},
		{"application", func(d *api.AccessDecision) { id := uuid.New(); d.Grant.Scope.ApplicationId = &id }},
		{"checked_at", func(d *api.AccessDecision) { d.CheckedAt = time.Time{} }},
		{"activated_at", func(d *api.AccessDecision) { d.Grant.ActivatedAt = time.Time{} }},
		{"check before activation", func(d *api.AccessDecision) { d.Grant.ActivatedAt = d.CheckedAt.Add(time.Second) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := decisionFixture(assignment)
			tc.change(&decision)
			data, err := json.Marshal(decision)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := readDecision(strings.NewReader(string(data)), assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
				t.Fatal("accepted mismatched grant", err)
			}
		})
	}

	for _, body := range []string{"", "null", `{}`, `{"unexpected":true}`, "not JSON", strings.Repeat("x", 65537)} {
		if _, err := readDecision(strings.NewReader(body), assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
			t.Fatal("accepted invalid response", err)
		}
	}

	data, err := json.Marshal(decisionFixture(assignment))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := readDecision(strings.NewReader(string(data)+` {}`), assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
		t.Fatal("accepted trailing JSON")
	}
}

func TestCheckAccessFailsClosed(t *testing.T) {
	assignment := assignmentFixture()
	ctx := agentidentity.WithVerifiedToken(t.Context(), assignment.AgentID, "agent-fixture")
	identity := &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service-fixture", nil }}
	for _, status := range []int{401, 403, 404, 422, 500, 501, 503, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				httpjson.Problem(w, status, "UNAVAILABLE")
			}))
			defer remote.Close()
			_, err := New(remote.URL, time.Second, identity).CheckAccess(ctx, assignment)
			want := domain.ErrAssignmentAccessUnavailable
			if status == 404 {
				want = domain.ErrAssignmentNotFound
			}

			if !errors.Is(err, want) {
				t.Fatalf("status=%d err=%v", status, err)
			}
		})
	}

	for _, untrusted := range []context.Context{t.Context(), agentidentity.WithVerifiedToken(t.Context(), uuid.New(), "other-agent")} {
		if _, err := New("http://127.0.0.1:1", time.Second, identity).CheckAccess(untrusted, assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
			t.Fatal(err)
		}
	}

	failedIdentity := &ServiceIdentityMock{TokenFunc: func() (string, error) { return "", errors.New("no service key") }}
	if _, err := New("http://127.0.0.1:1", time.Second, failedIdentity).CheckAccess(ctx, assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
		t.Fatal(err)
	}
}

func TestCheckAccessTimeoutCancellationAndRedirect(t *testing.T) {
	assignment := assignmentFixture()
	ctx := agentidentity.WithVerifiedToken(t.Context(), assignment.AgentID, "agent-fixture")
	identity := &ServiceIdentityMock{TokenFunc: func() (string, error) { return "service-fixture", nil }}
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	if _, err := New(slow.URL, 20*time.Millisecond, identity).CheckAccess(ctx, assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
		t.Fatal(err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := New(slow.URL, time.Second, identity).CheckAccess(cancelled, assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) {
		t.Fatal(err)
	}

	targetCalls := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls++ }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	if _, err := New(redirect.URL, time.Second, identity).CheckAccess(ctx, assignment); !errors.Is(err, domain.ErrAssignmentAccessUnavailable) || targetCalls != 0 {
		t.Fatalf("redirect leaked credentials: calls=%d err=%v", targetCalls, err)
	}
}
