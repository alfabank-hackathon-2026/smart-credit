package httpapi

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg httpapi -out respond_mocks_test.go ./assignment Responder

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
)

func TestAssignmentResponseHTTP(t *testing.T) {
	agentID, id, key := uuid.New(), uuid.New(), uuid.New()
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: agentID, Role: "AGENT"}, nil
	}}
	for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
		t.Run(action, func(t *testing.T) {
			responder := &ResponderMock{ExecuteFunc: func(_ context.Context, cmd model.AssignmentCommand) (domain.Assignment, error) {
				if cmd.AgentID != agentID || cmd.AssignmentID != id || cmd.Key != key || cmd.Version != 7 || cmd.Action != action ||
					cmd.Metadata.Traceparent != "00-11111111111111111111111111111111-2222222222222222-01" ||
					cmd.Metadata.Tracestate != "vendor=value" {
					t.Fatalf("wrong command: %+v", cmd)
				}
				status, reason := domain.StatusPendingActivation, ""
				if action == domain.ActionDecline {
					status, reason = domain.StatusDeclined, domain.ReasonAgentDeclined
				}
				// Even a populated internal grant cannot escape in a command response.
				grantID, grantVersion := uuid.New(), int64(1)
				return domain.Assignment{
					ID: id, AgentID: agentID, AssistanceID: uuid.New(), RequestID: uuid.New(),
					OrgID: uuid.New(), Scope: domain.Scope{NeedID: uuid.New()}, RequestVersion: 2,
					Version: 8, Status: status, Reason: reason, OfferedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute),
					GrantID: &grantID, GrantVersion: &grantVersion,
				}, nil
			}}
			handler := New(nil, nil, time.Second, verifier, nil, responder, nil)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/agent/assignments/"+id.String()+"/"+action, nil)
			request.Header.Set("Authorization", "Bearer checked-agent")
			request.Header.Set("Idempotency-Key", key.String())
			request.Header.Set("If-Match", `"7"`)
			request.Header.Set("traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
			request.Header.Set("tracestate", "vendor=value")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			want := http.StatusAccepted
			if action == domain.ActionDecline {
				want = http.StatusOK
			}
			if response.Code != want || response.Header().Get("ETag") != `"8"` || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body["grant_id"]; ok {
				t.Fatal("grant leaked")
			}
			if _, ok := body["grant_version"]; ok {
				t.Fatal("grant version leaked")
			}
			if body["assignment_version"] != float64(8) {
				t.Fatalf("body=%v", body)
			}
		})
	}
}

func TestAssignmentResponseHTTPValidation(t *testing.T) {
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: uuid.New(), Role: "AGENT"}, nil
	}}
	for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
		for _, tc := range []struct{ id, key, version string }{
			{uuid.NewString(), uuid.NewString(), ""},
			{uuid.NewString(), uuid.NewString(), "7"},
			{uuid.NewString(), uuid.NewString(), `W/"7"`},
			{uuid.NewString(), uuid.NewString(), `"-1"`},
			{uuid.NewString(), uuid.NewString(), `"0"`},
			{uuid.NewString(), uuid.NewString(), `"9223372036854775808"`},
			{uuid.NewString(), uuid.NewString(), `"7", "8"`},
			{uuid.NewString(), "", `"7"`},
			{uuid.NewString(), "bad", `"7"`},
			{uuid.NewString(), uuid.Nil.String(), `"7"`},
			{"bad", uuid.NewString(), `"7"`},
			{uuid.Nil.String(), uuid.NewString(), `"7"`},
		} {
			responder := &ResponderMock{ExecuteFunc: func(context.Context, model.AssignmentCommand) (domain.Assignment, error) {
				t.Fatal("invalid command reached usecase")
				return domain.Assignment{}, nil
			}}
			handler := New(nil, nil, time.Second, verifier, nil, responder, nil)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/agent/assignments/"+tc.id+"/"+action, nil)
			request.Header.Set("Authorization", "Bearer checked-agent")
			request.Header.Set("Idempotency-Key", tc.key)
			request.Header.Set("If-Match", tc.version)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("action=%s input=%+v status=%d body=%s", action, tc, response.Code, response.Body.String())
			}
		}
	}
}

func TestAssignmentResponseHTTPErrors(t *testing.T) {
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: uuid.New(), Role: "AGENT"}, nil
	}}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrAssignmentNotFound, 404, "ASSIGNMENT_NOT_FOUND"},
		{domain.ErrAssignmentVersionConflict, 409, "VERSION_CONFLICT"},
		{domain.ErrAssignmentStateConflict, 409, "ASSIGNMENT_STATE_CONFLICT"},
		{domain.ErrOfferExpired, 409, "OFFER_EXPIRED"},
		{domain.ErrRequestClosed, 409, "REQUEST_CLOSED"},
		{domain.ErrScopeChanged, 409, "SCOPE_CHANGED"},
		{domain.ErrIdempotencyConflict, 409, "IDEMPOTENCY_CONFLICT"},
		{domain.ErrAssignmentCommandUnavailable, 503, "SERVICE_UNAVAILABLE"},
	} {
		for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
			responder := &ResponderMock{ExecuteFunc: func(context.Context, model.AssignmentCommand) (domain.Assignment, error) {
				return domain.Assignment{}, tc.err
			}}
			handler := New(nil, nil, time.Second, verifier, nil, responder, nil)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/agent/assignments/"+uuid.NewString()+"/"+action, nil)
			request.Header.Set("Authorization", "Bearer checked-agent")
			request.Header.Set("Idempotency-Key", uuid.NewString())
			request.Header.Set("If-Match", `"1"`)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) ||
				response.Header().Get("Content-Type") != "application/problem+json" || response.Header().Get("ETag") != "" ||
				response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
			}
		}
	}
}
