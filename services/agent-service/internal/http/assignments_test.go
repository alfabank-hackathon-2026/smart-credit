package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/read"
)

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg httpapi -out assignments_mocks_test.go ../usecase/assignment/read Assignments AccessChecker

func TestAssignmentHTTPContract(t *testing.T) {
	agentID, foreignAgentID := uuid.New(), uuid.New()
	id, foreignID, activeID, pendingID, closedID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	grantID := uuid.New()
	grantVersion := int64(5)
	now := time.Now().UTC().Truncate(time.Microsecond)
	item := domain.Assignment{
		ID: id, AgentID: agentID, AssistanceID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(),
		Scope: domain.Scope{NeedID: uuid.New()}, RequestVersion: 3, Version: 7,
		Status: "OFFERED", OfferedAt: now, ExpiresAt: now.Add(time.Minute),
	}
	repo := &AssignmentsMock{
		GetFunc: func(_ context.Context, agent, assignmentID uuid.UUID) (domain.Assignment, error) {
			if agent != agentID {
				t.Fatalf("unverified identity: %s", agent)
			}

			result := item
			result.ID = assignmentID
			switch assignmentID {
			case id:
			case activeID:
				result.Status = "ACTIVE"
				result.GrantID, result.GrantVersion = &grantID, &grantVersion
			case pendingID:
				result.Status = "PENDING_ACTIVATION"
			case closedID:
				result.Status, result.Reason = "CLOSED", "CLIENT_CANCELLED"
				result.GrantID, result.GrantVersion = &grantID, &grantVersion
			case foreignID:
				return domain.Assignment{}, domain.ErrAssignmentNotFound
			default:
				return domain.Assignment{}, domain.ErrAssignmentNotFound
			}

			return result, nil
		},
		ListFunc: func(_ context.Context, filter model.AssignmentFilter) ([]domain.Assignment, error) {
			if filter.AgentID != agentID {
				t.Fatal("list uses wrong agent")
			}

			if filter.Status == "ACTIVE" {
				active := item
				active.Status = "ACTIVE"

				return []domain.Assignment{item, active}, nil
			}

			if filter.Status == "CLOSED" {
				return nil, nil
			}

			return []domain.Assignment{item}, nil
		},
	}
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: agentID, Role: "AGENT"}, nil
	}}
	handler := New(nil, nil, time.Second, verifier, read.New(repo, nil, time.Second), nil, nil)
	cases := []struct {
		path   string
		status int
		etag   string
	}{
		{"/agent/assignments", 200, ""},
		{"/agent/assignments?status=OFFERED&limit=1", 200, ""},
		{"/agent/assignments?status=CLOSED", 200, ""},
		{"/agent/assignments/" + id.String(), 200, `"7"`},
		{"/agent/assignments/" + pendingID.String(), 200, `"7"`},
		{"/agent/assignments/" + closedID.String(), 200, `"7"`},
		{"/agent/assignments/" + foreignID.String(), 404, ""},
		{"/agent/assignments/" + uuid.NewString(), 404, ""},
		{"/agent/assignments/" + activeID.String(), 503, ""},
		{"/agent/assignments?status=ACTIVE", 503, ""},
		{"/agent/assignments?limit=0", 400, ""},
		{"/agent/assignments?limit=101", 400, ""},
		{"/agent/assignments?limit=x", 400, ""},
		{"/agent/assignments?status=UNKNOWN", 400, ""},
		{"/agent/assignments?status=", 400, ""},
		{"/agent/assignments?cursor=bad", 400, ""},
		{"/agent/assignments?cursor=", 400, ""},
		{"/agent/assignments?agent_id=" + foreignAgentID.String(), 400, ""},
		{"/agent/assignments?org_id=" + uuid.NewString(), 400, ""},
		{"/agent/assignments?status=OFFERED&status=ACTIVE", 400, ""},
		{"/agent/assignments/not-a-uuid", 400, ""},
		{"/agent/assignments/" + uuid.Nil.String(), 400, ""},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
			request.Header.Set("Authorization", "Bearer fixture")
			request.Header.Set("If-None-Match", `"7"`)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("ETag") != tc.etag {
				t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
			}

			body := response.Body.String()
			if strings.Contains(body, "grant_id") || strings.Contains(body, "grant_version") || strings.Contains(body, "company") || strings.Contains(body, "documents") {
				t.Fatalf("unexpected projection: %s", body)
			}

			if tc.status != 200 && (strings.Contains(body, item.AssistanceID.String()) || strings.Contains(body, `"items"`)) {
				t.Fatalf("error leaked data: %s", body)
			}

			if tc.path == "/agent/assignments?status=CLOSED" && !strings.Contains(body, `"items":[]`) {
				t.Fatalf("empty list must be an array: %s", body)
			}

			if tc.path == "/agent/assignments/"+id.String() {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil {
					t.Fatal(err)
				}

				if len(fields) != 11 || fields["scope"] == nil || fields["assignment_version"] == nil {
					t.Fatalf("routing projection=%s", body)
				}
			}
		})
	}
}

func TestActiveAssignmentHTTPAccessDecision(t *testing.T) {
	agentID, grantID := uuid.New(), uuid.New()
	version := int64(1)
	item := domain.Assignment{
		ID: uuid.New(), AgentID: agentID, AssistanceID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(),
		Scope: domain.Scope{NeedID: uuid.New()}, Version: 7, RequestVersion: 1, Status: "ACTIVE",
		GrantID: &grantID, GrantVersion: &version,
	}
	repo := &AssignmentsMock{
		GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return item, nil },
		ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
			return []domain.Assignment{item}, nil
		},
	}
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: agentID, Role: "AGENT"}, nil
	}}
	for _, tc := range []struct {
		name    string
		failure error
		status  int
	}{
		{"allowed", nil, 200},
		{"revoked", domain.ErrAssignmentNotFound, 404},
		{"unavailable", domain.ErrAssignmentAccessUnavailable, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checker := &AccessCheckerMock{CheckAccessFunc: func(context.Context, domain.Assignment) (int64, error) { return 2, tc.failure }}
			handler := New(nil, nil, time.Second, verifier, read.New(repo, checker, time.Second), nil, nil)
			for _, path := range []string{"/agent/assignments", "/agent/assignments/" + item.ID.String()} {
				request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
				request.Header.Set("Authorization", "Bearer fixture")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != tc.status || response.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
				}
				if tc.status == 200 {
					if !strings.Contains(response.Body.String(), `"grant_version":2`) || !strings.Contains(response.Body.String(), grantID.String()) {
						t.Fatalf("missing verified grant: %s", response.Body.String())
					}
				} else if strings.Contains(response.Body.String(), item.ID.String()) || response.Header().Get("ETag") != "" {
					t.Fatalf("denied response leaked resource: %s", response.Body.String())
				}
			}
			if len(checker.CheckAccessCalls()) != 2 {
				t.Fatalf("access not checked per read: %d", len(checker.CheckAccessCalls()))
			}
		})
	}
}
