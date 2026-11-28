package assistantauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCurrentAuthorizedMembershipAndAvailability(t *testing.T) {
	id, org := uuid.New(), uuid.New()
	expected := Identity{ID: id, OrgID: org, Role: "CLIENT", CanSubmit: true, Expires: time.Now().Add(time.Minute).Unix()}
	for _, tc := range []struct {
		name   string
		status int
		role   string
		submit bool
		expiry int64
		want   error
	}{
		{"current", 200, "CLIENT", true, expected.Expires, nil},
		{"changed role", 200, "ANALYST", true, expected.Expires, ErrForbidden},
		{"changed submission permission", 200, "CLIENT", false, expected.Expires, ErrForbidden},
		{"expired", 200, "CLIENT", true, 1, ErrUnauthenticated},
		{"inactive", 401, "", false, expected.Expires, ErrUnauthenticated},
		{"directory unavailable", 500, "", false, expected.Expires, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.URL.Path != "/auth/me" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("wrong auth endpoint or bearer")
				}
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"id":"%s","role":"%s","can_submit":%t,"organization":{"id":"%s"}}`, id, tc.role, tc.submit, org)
			}))
			defer server.Close()
			p := expected
			p.Expires = tc.expiry
			err := Current(context.Background(), server.Client(), server.URL+"/.well-known/jwks.json", "test", p)
			if !errors.Is(err, tc.want) || reads != 0 && tc.expiry == 1 {
				t.Fatalf("check=%v reads=%d", err, reads)
			}
		})
	}
}
