package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGeneratedRoutes(t *testing.T) {
	handler := New(nil, nil, time.Second)

	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/healthz", http.StatusNoContent},
		{"/readyz", http.StatusServiceUnavailable},
		{"/agent/assignments", http.StatusNotImplemented},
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
