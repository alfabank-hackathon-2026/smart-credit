package handoffclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

func TestResolveUsesOnlyFixedOriginAndJSONCredential(t *testing.T) {
	want := model.HandoffIdentity{UserID: uuid.New(), OrgID: uuid.New(), ApplicationID: uuid.New()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/client/session-handoffs/resolve" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid verification request")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["token"] != "secret" || len(body) != 1 {
			t.Error("invalid credential body")
		}
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer server.Close()
	got, err := New(server.URL).Resolve(t.Context(), "secret")
	if err != nil || got != want {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestResolveRejectsRedirectsAndBadOrOversizedResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unknown", 404, "", domain.ErrUnauthorized}, {"expired", 410, "", domain.ErrUnauthorized}, {"failed", 500, "", domain.ErrUnavailable}, {"redirect", 302, "", domain.ErrUnavailable}, {"malformed", 200, "not JSON", domain.ErrUnavailable}, {"large", 200, string(make([]byte, 9000)), domain.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "http://invalid.example/secret")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			if _, err := New(server.URL).Resolve(t.Context(), "secret"); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
