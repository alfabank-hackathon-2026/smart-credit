package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOfferAssignment(t *testing.T) {
	now := time.Now().UTC()
	appID := uuid.New()
	request := Assistance{
		ID:                 uuid.New(),
		RequestID:          uuid.New(),
		OrgID:              uuid.New(),
		Scope:              Scope{NeedID: uuid.New(), ApplicationID: &appID},
		RequestVersion:     2,
		ConsentVersion:     1,
		ClientEventVersion: 2,
		Lifecycle:          StatusOpen,
		CreatedAt:          now,
	}

	id, agentID := uuid.New(), uuid.New()
	a, err := OfferAssignment(id, request, agentID, now, 5*time.Minute)
	if err != nil ||
		a.ID != id ||
		a.AssistanceID != request.ID ||
		a.RequestID != request.RequestID ||
		a.OrgID != request.OrgID ||
		a.Scope.NeedID != request.Scope.NeedID ||
		a.Scope.ApplicationID == nil ||
		*a.Scope.ApplicationID != appID ||
		a.RequestVersion != 2 || a.AgentID != agentID || a.Version != 1 || a.Status != "OFFERED" ||
		!a.OfferedAt.Equal(now) || !a.ExpiresAt.Equal(now.Add(5*time.Minute)) || a.GrantID != nil ||
		a.GrantVersion != nil {
		t.Fatalf("offer=%+v err=%v", a, err)
	}

	for _, tc := range []struct {
		name    string
		change  func(*Assistance)
		id      uuid.UUID
		agentID uuid.UUID
		now     time.Time
		ttl     time.Duration
	}{
		{"missing id", func(*Assistance) {}, uuid.Nil, agentID, now, time.Minute},
		{"missing agent", func(*Assistance) {}, id, uuid.Nil, now, time.Minute},
		{"missing clock", func(*Assistance) {}, id, agentID, time.Time{}, time.Minute},
		{"no TTL", func(*Assistance) {}, id, agentID, now, 0},
		{"invalid request", func(a *Assistance) { a.Scope.NeedID = uuid.Nil }, id, agentID, now, time.Minute},
		{"closed request", func(a *Assistance) {
			reason := "CLIENT_CANCELLED"
			a.Lifecycle = StatusClosed
			a.CloseReason = &reason
			a.ClosedAt = &now
		}, id, agentID, now, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := request
			tc.change(&changed)
			if _, err := OfferAssignment(tc.id, changed, tc.agentID, tc.now, tc.ttl); err == nil {
				t.Fatal("invalid offer accepted")
			}
		})
	}
}
