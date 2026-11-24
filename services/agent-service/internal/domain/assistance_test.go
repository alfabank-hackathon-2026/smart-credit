package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAssistanceReplacement(t *testing.T) {
	current := Assistance{
		ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(),
		Scope: Scope{NeedID: uuid.New()}, RequestVersion: 1, ConsentVersion: 1, ClientEventVersion: 2,
		Lifecycle: "OPEN", CreatedAt: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC),
	}
	for _, tc := range []struct {
		name     string
		change   func(*Assistance, *Assistance)
		apply    bool
		conflict bool
	}{
		{"new version", func(a, _ *Assistance) { a.ClientEventVersion = 3 }, true, false},
		{"duplicate version", func(_, _ *Assistance) {}, false, false},
		{"stale version", func(a, _ *Assistance) { a.ClientEventVersion = 1 }, false, false},
		{"cannot reopen", func(a, b *Assistance) { a.ClientEventVersion = 3; b.Lifecycle = "CLOSED" }, false, false},
		{"foreign organization", func(a, _ *Assistance) { a.OrgID = uuid.New() }, false, true},
		{"foreign need", func(a, _ *Assistance) { a.Scope.NeedID = uuid.New() }, false, true},
		{"foreign request", func(a, _ *Assistance) { a.RequestID = uuid.New() }, false, true},
		{"regressing request", func(a, b *Assistance) { a.ClientEventVersion = 3; b.RequestVersion = 2 }, false, true},
		{"scope change without version", func(a, _ *Assistance) { id := uuid.New(); a.ClientEventVersion = 3; a.Scope.ApplicationID = &id }, false, true},
		{"need becomes application", func(a, _ *Assistance) {
			id := uuid.New()
			a.ClientEventVersion = 3
			a.RequestVersion = 2
			a.Scope.ApplicationID = &id
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incoming, previous := current, current
			tc.change(&incoming, &previous)
			applied, err := incoming.CanReplace(previous)

			if applied != tc.apply || errors.Is(err, ErrEventConflict) != tc.conflict {
				t.Fatalf("applied=%v err=%v", applied, err)
			}
		})
	}
}

func TestCloseAssignment(t *testing.T) {
	for _, status := range []string{"OFFERED", "PENDING_ACTIVATION", "ACTIVE"} {
		closed, err := (Assignment{Version: 1, Status: status}).Close("NEED_COMPLETED")

		if err != nil || closed.Status != "CLOSED" || closed.Version != 2 || closed.Reason != "REQUEST_CLOSED" {
			t.Fatalf("close %s: %+v, %v", status, closed, err)
		}
	}
	for _, status := range []string{"DECLINED", "EXPIRED", "ACTIVATION_REJECTED", "CLOSED"} {
		if _, err := (Assignment{Version: 1, Status: status}).Close("CLIENT_CANCELLED"); !errors.Is(err, ErrEventConflict) {
			t.Fatalf("close %s: %v", status, err)
		}
	}
}
