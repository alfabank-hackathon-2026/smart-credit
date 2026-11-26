package domain

import (
	"testing"
	"time"
)

func TestAssignmentExpiration(t *testing.T) {
	expiresAt := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	offered := Assignment{Status: StatusOffered, Version: 7, ExpiresAt: expiresAt}

	for _, tc := range []struct {
		name    string
		now     time.Time
		expired bool
	}{
		{"before deadline", expiresAt.Add(-time.Nanosecond), false},
		{"at deadline", expiresAt, true},
		{"after deadline", expiresAt.Add(time.Nanosecond), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, changed := offered.Expire(tc.now)
			if changed != tc.expired {
				t.Fatalf("changed=%v want=%v", changed, tc.expired)
			}

			if changed && (result.Status != StatusExpired || result.Reason != ReasonOfferTimeout ||
				result.Version != 8 || !result.ExpiresAt.Equal(expiresAt)) {
				t.Fatalf("expired=%+v", result)
			}

			if offered.Status != StatusOffered || offered.Version != 7 {
				t.Fatal("expiration mutated original snapshot")
			}

			if changed {
				if _, again := result.Expire(tc.now); again {
					t.Fatal("expired twice")
				}
			}
		})
	}

	for _, status := range []string{StatusPendingActivation, "ACTIVE", StatusDeclined, StatusExpired, "ACTIVATION_REJECTED", StatusClosed} {
		t.Run(status, func(t *testing.T) {
			a := offered
			a.Status = status
			if _, changed := a.Expire(expiresAt.Add(time.Hour)); changed {
				t.Fatalf("expired status %s", status)
			}
		})
	}
}
