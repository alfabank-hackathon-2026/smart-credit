package httpapi

import (
	"context"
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

func TestAssignmentQueueHTTP(t *testing.T) {
	agentID, revokedID, offeredID, grantID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	version := int64(1)
	repo := &AssignmentsMock{ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
		return []domain.Assignment{
			{ID: revokedID, AgentID: agentID, Status: "ACTIVE", GrantID: &grantID, GrantVersion: &version},
			{ID: offeredID, AgentID: agentID, Status: "OFFERED"},
		}, nil
	}}
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: agentID, Role: "AGENT"}, nil
	}}

	for _, test := range []struct {
		query  string
		denial error
		status int
	}{
		{"", domain.ErrAssignmentNotFound, http.StatusNotFound},
		{"?skip_revoked=false", domain.ErrAssignmentNotFound, http.StatusNotFound},
		{"?skip_revoked=true", domain.ErrAssignmentNotFound, http.StatusOK},
		{"?skip_revoked=true", domain.ErrAssignmentAccessUnavailable, http.StatusServiceUnavailable},
		{"?skip_revoked=unknown", nil, http.StatusBadRequest},
		{"?skip_revoked=true&skip_revoked=false", nil, http.StatusBadRequest},
	} {
		t.Run(test.query+http.StatusText(test.status), func(t *testing.T) {
			access := &AccessCheckerMock{CheckAccessFunc: func(context.Context, domain.Assignment) (int64, error) {
				return 0, test.denial
			}}
			handler := New(nil, nil, time.Second, verifier, read.New(repo, access, time.Second), nil, nil)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/agent/assignments"+test.query, nil)
			request.Header.Set("Authorization", "Bearer fixture")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			body := response.Body.String()
			if response.Code != test.status || response.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(body, revokedID.String()) || strings.Contains(body, grantID.String()) ||
				strings.Contains(body, offeredID.String()) != (test.status == http.StatusOK) {
				t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), body)
			}
		})
	}
}
