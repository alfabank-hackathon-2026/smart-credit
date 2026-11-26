package httpapi

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg httpapi -out mocks_test.go ./middleware/auth Verifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

func TestGeneratedRoutes(t *testing.T) {
	handler := New(nil, nil, time.Second, nil, nil, nil, nil)

	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/healthz", http.StatusNoContent},
		{"/readyz", http.StatusServiceUnavailable},
		{"/agent/assignments", http.StatusUnauthorized},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil))

			if response.Code != tc.status {
				t.Fatalf("status=%d want=%d", response.Code, tc.status)
			}
		})
	}
}

func TestBusinessRoutesRequireAgent(t *testing.T) {
	verifier := &VerifierMock{VerifyFunc: func(context.Context, string) (jwt.Principal, error) {
		return jwt.Principal{UserID: uuid.New(), Role: "AGENT"}, nil
	}}
	handler := New(nil, nil, time.Second, verifier, nil, nil, nil)
	id := uuid.NewString()
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/agent/assignments", ""},
		{http.MethodGet, "/agent/assignments/" + id, ""},
		{http.MethodPost, "/agent/assignments/" + id + "/accept", ""},
		{http.MethodPost, "/agent/assignments/" + id + "/decline", "{}"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			for _, authorized := range []bool{false, true} {
				request := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader(tc.body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Idempotency-Key", uuid.NewString())
				request.Header.Set("If-Match", `"1"`)
				want := http.StatusUnauthorized
				if authorized {
					request.Header.Set("Authorization", "Bearer fixture")
					want = http.StatusServiceUnavailable
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("missing no-store on assignment response")
				}
				if response.Code != want {
					t.Fatalf("authorized=%v status=%d want=%d body=%s", authorized, response.Code, want, response.Body.String())
				}
			}
		})
	}
}
