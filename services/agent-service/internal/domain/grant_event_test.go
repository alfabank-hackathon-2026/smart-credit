package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGrantEventIdentityAndVersions(t *testing.T) {
	request := Assistance{ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(), Scope: Scope{NeedID: uuid.New()}, RequestVersion: 7, ConsentVersion: 3, ClientEventVersion: 101, Lifecycle: StatusOpen, CreatedAt: time.Now().UTC()}
	a, err := OfferAssignment(uuid.New(), request, uuid.New(), request.CreatedAt, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	a.Status = StatusPendingActivation
	a.Version = 13
	g := Grant{ID: uuid.New(), Version: 2, AssistanceID: a.AssistanceID, RequestID: a.RequestID, AssignmentID: a.ID, AgentID: a.AgentID, OrgID: a.OrgID, Scope: a.Scope, Status: StatusActive, ActivatedAt: request.CreatedAt.Add(time.Second)}
	if err := g.ValidateSnapshot(request); err != nil {
		t.Fatal(err)
	}
	active, err := a.Activate(request, g)
	if err != nil || active.Version != 14 || *active.GrantVersion != 2 {
		t.Fatalf("active=%+v err=%v", active, err)
	}
	for _, tc := range []struct {
		name     string
		change   func(*Assignment, *Assistance, *Grant)
		conflict bool
	}{
		{"same grant after HTTP", func(*Assignment, *Assistance, *Grant) {}, false},
		{"older grant", func(_ *Assignment, _ *Assistance, g *Grant) { g.Version-- }, false},
		{"new active grant version has no defined transition", func(_ *Assignment, _ *Assistance, g *Grant) { g.Version++ }, true},
		{"different grant", func(_ *Assignment, _ *Assistance, g *Grant) { g.ID = uuid.New() }, true},
		{"different assignment", func(_ *Assignment, _ *Assistance, g *Grant) { g.AssignmentID = uuid.New() }, true},
		{"different agent", func(_ *Assignment, _ *Assistance, g *Grant) { g.AgentID = uuid.New() }, true},
		{"different org", func(_ *Assignment, _ *Assistance, g *Grant) { g.OrgID = uuid.New() }, true},
		{"different request", func(_ *Assignment, _ *Assistance, g *Grant) { g.RequestID = uuid.New() }, true},
		{"different assistance", func(_ *Assignment, _ *Assistance, g *Grant) { g.AssistanceID = uuid.New() }, true},
		{"different need", func(_ *Assignment, _ *Assistance, g *Grant) { g.Scope.NeedID = uuid.New() }, true},
		{"different application", func(_ *Assignment, _ *Assistance, g *Grant) { id := uuid.New(); g.Scope.ApplicationID = &id }, true},
		{"wrong request version", func(_ *Assignment, r *Assistance, _ *Grant) { r.RequestVersion++ }, true},
		{"offered cannot activate", func(a *Assignment, _ *Assistance, _ *Grant) { a.Status = StatusOffered }, true},
		{"closed identity can be checked without reopening", func(a *Assignment, _ *Assistance, _ *Grant) { a.Status = StatusClosed }, false},
		{"revoked version must advance", func(_ *Assignment, r *Assistance, g *Grant) {
			r.Lifecycle = StatusClosed
			r.RequestVersion++
			g.Status = "REVOKED"
		}, true},
		{"revoked version independent of request and assignment", func(_ *Assignment, r *Assistance, g *Grant) {
			r.Lifecycle = StatusClosed
			r.RequestVersion++
			g.Status = "REVOKED"
			g.Version++
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate, snapshot, grant := active, request, g
			tc.change(&candidate, &snapshot, &grant)
			err := candidate.ValidateGrantEvent(snapshot, grant)
			if errors.Is(err, ErrEventConflict) != tc.conflict || (err != nil && !tc.conflict) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
