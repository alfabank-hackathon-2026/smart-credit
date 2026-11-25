package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAssignmentRespond(t *testing.T) {
	now := time.Now().UTC()
	request := Assistance{
		ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(),
		Scope: Scope{NeedID: uuid.New()}, RequestVersion: 2, Lifecycle: StatusOpen,
	}
	offered := Assignment{
		ID: uuid.New(), AgentID: uuid.New(), AssistanceID: request.ID,
		RequestID: request.RequestID, OrgID: request.OrgID, Scope: request.Scope,
		RequestVersion: request.RequestVersion, Version: 3, Status: StatusOffered,
		OfferedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute),
	}

	for _, action := range []string{ActionAccept, ActionDecline} {
		t.Run(action, func(t *testing.T) {
			result, err := offered.Respond(request, 3, action, now)
			want, reason := StatusPendingActivation, ""
			if action == ActionDecline {
				want, reason = StatusDeclined, ReasonAgentDeclined
			}
			if err != nil || result.Status != want || result.Reason != reason || result.Version != 4 ||
				result.GrantID != nil || result.GrantVersion != nil || result.ID != offered.ID {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}

	cases := []struct {
		name   string
		change func(*Assignment, *Assistance)
		want   error
	}{
		{"closed request", func(_ *Assignment, r *Assistance) { r.Lifecycle = StatusClosed }, ErrRequestClosed},
		{"changed request version", func(_ *Assignment, r *Assistance) { r.RequestVersion++ }, ErrScopeChanged},
		{"changed need", func(_ *Assignment, r *Assistance) { r.Scope.NeedID = uuid.New() }, ErrScopeChanged},
		{"changed application", func(_ *Assignment, r *Assistance) { id := uuid.New(); r.Scope.ApplicationID = &id }, ErrScopeChanged},
		{"stale version", func(a *Assignment, _ *Assistance) { a.Version++ }, ErrAssignmentVersionConflict},
		{"expiry boundary", func(a *Assignment, _ *Assistance) { a.ExpiresAt = now }, ErrOfferExpired},
		{"past expiry", func(a *Assignment, _ *Assistance) { a.ExpiresAt = now.Add(-time.Nanosecond) }, ErrOfferExpired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, action := range []string{ActionAccept, ActionDecline} {
				a, r := offered, request
				tc.change(&a, &r)
				if _, err := a.Respond(r, 3, action, now); !errors.Is(err, tc.want) {
					t.Fatalf("action=%s err=%v want=%v", action, err, tc.want)
				}
			}
		})
	}
	for _, status := range []string{StatusPendingActivation, "ACTIVE", StatusDeclined, "EXPIRED", "ACTIVATION_REJECTED", StatusClosed} {
		t.Run(status, func(t *testing.T) {
			a := offered
			a.Status = status
			for _, action := range []string{ActionAccept, ActionDecline} {
				if _, err := a.Respond(request, 3, action, now); !errors.Is(err, ErrAssignmentStateConflict) {
					t.Fatalf("action=%s err=%v", action, err)
				}
			}
		})
	}
}
