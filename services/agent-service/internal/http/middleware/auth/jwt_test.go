package authmiddleware

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg authmiddleware -out mocks_test.go . Verifier

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/agentidentity"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

func TestRequireAgent(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		name      string
		header    string
		principal jwt.Principal
		err       error
		status    int
		calls     int
	}{
		{name: "missing", status: 401},
		{name: "basic", header: "Basic fixture", status: 401},
		{name: "empty bearer", header: "Bearer", status: 401},
		{name: "extra fields", header: "Bearer a b", status: 401},
		{name: "invalid", header: "Bearer fixture", err: jwt.ErrInvalidToken, status: 401, calls: 1},
		{name: "unavailable", header: "Bearer fixture", err: errors.New("JWKS unavailable"), status: 401, calls: 1},
		{name: "empty subject", header: "Bearer fixture", principal: jwt.Principal{Role: "AGENT"}, status: 401, calls: 1},
		{name: "client", header: "Bearer fixture", principal: jwt.Principal{UserID: id, Role: "CLIENT"}, status: 403, calls: 1},
		{name: "analyst", header: "Bearer fixture", principal: jwt.Principal{UserID: id, Role: "ANALYST"}, status: 403, calls: 1},
		{name: "admin", header: "Bearer fixture", principal: jwt.Principal{UserID: id, Role: "ADMIN"}, status: 403, calls: 1},
		{name: "agent", header: "bEaReR fixture", principal: jwt.Principal{UserID: id, Role: "AGENT"}, status: 204, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifier := &VerifierMock{VerifyFunc: func(_ context.Context, token string) (jwt.Principal, error) {
				if token != "fixture" {
					t.Fatalf("unexpected token %q", token)
				}
				return tc.principal, tc.err
			}}
			handler := RequireAgent(verifier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, ok := AgentID(r.Context())
				if !ok || got != id {
					t.Fatalf("agent ID=%s ok=%v", got, ok)
				}
				token, ok := agentidentity.Token(r.Context(), id)
				if !ok || token != "fixture" {
					t.Fatal("verified JWT not retained")
				}
				if _, ok := agentidentity.Token(r.Context(), uuid.New()); ok {
					t.Fatal("JWT reused for a different agent")
				}

				w.WriteHeader(http.StatusNoContent)
			}))
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/agent/assignments", nil)
			request.Header.Set("Authorization", tc.header)
			request.Header.Set("X-Agent-Authorization", "Bearer forged")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status || len(verifier.VerifyCalls()) != tc.calls {
				t.Fatalf("status=%d calls=%d", response.Code, len(verifier.VerifyCalls()))
			}
			if tc.status == http.StatusUnauthorized && response.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("missing Bearer challenge")
			}
		})
	}
}

func TestPublicRoutesAndMissingVerifier(t *testing.T) {
	if _, ok := AgentID(t.Context()); ok {
		t.Fatal("agent identity present without authentication")
	}
	handler := RequireAgent(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, path := range []string{"/healthz", "/readyz", "/agent/assignments"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer fixture")
		handler.ServeHTTP(response, request)
		want := http.StatusNoContent
		if path == "/agent/assignments" {
			want = http.StatusUnauthorized
		}
		if response.Code != want {
			t.Fatalf("path=%s status=%d want=%d", path, response.Code, want)
		}
	}
}
