package workflow

import (
	"net/http"
	"strings"
	"testing"
)

func TestWorkspaceRouteAllowlist(t *testing.T) {
	for _, tc := range []struct {
		method, suffix string
		allowed        bool
	}{
		{http.MethodGet, "", true},
		{http.MethodGet, "/documents/document-id", true},
		{http.MethodPost, "/recommendations", true},
		{http.MethodPost, "/packages", true},
		{http.MethodPost, "/documents", true},
		{http.MethodPost, "/document-requests", true},
		{http.MethodPost, "/document-review", true},
		{http.MethodGet, "/documents/document-id/extra", false},
		{http.MethodPost, "/documents/document-id", false},
		{http.MethodGet, "/document-requests", false},
		{http.MethodDelete, "/documents/document-id", false},
		{http.MethodPost, "/package-review", false},
	} {
		t.Run(tc.method+tc.suffix, func(t *testing.T) {
			parts := strings.Split("agent/assignments/assignment-id/workspace"+tc.suffix, "/")
			if got := allowedWorkspaceRoute(tc.method, tc.suffix, parts); got != tc.allowed {
				t.Fatalf("allowed=%v, want %v", got, tc.allowed)
			}
		})
	}
}
