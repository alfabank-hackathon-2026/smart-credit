package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRebindRequiresNewRequestAndGrantVersions(t *testing.T) {
	grantID := uuid.New()
	version := int64(1)
	a := Assignment{ID: uuid.New(), AssistanceID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(), AgentID: uuid.New(), Scope: Scope{NeedID: uuid.New()}, RequestVersion: 1, Version: 3, Status: StatusActive, GrantID: &grantID, GrantVersion: &version}
	application := uuid.New()
	request := Assistance{ID: a.AssistanceID, RequestID: a.RequestID, OrgID: a.OrgID, Scope: Scope{NeedID: a.Scope.NeedID, ApplicationID: &application}, RequestVersion: 2, Lifecycle: StatusOpen}
	grant := Grant{ID: grantID, Version: 2, AssistanceID: a.AssistanceID, RequestID: a.RequestID, AssignmentID: a.ID, AgentID: a.AgentID, OrgID: a.OrgID, Scope: request.Scope, Status: StatusActive, ActivatedAt: time.Now()}
	updated, err := a.Rebind(request, grant)
	if err != nil || updated.Version != 4 || *updated.Scope.ApplicationID != application || updated.RequestVersion != 2 || *updated.GrantVersion != 2 {
		t.Fatalf("rebind: %+v %v", updated, err)
	}
	for _, mutate := range []func(*Assistance, *Grant){
		func(r *Assistance, _ *Grant) { r.RequestVersion = 1 }, func(_ *Assistance, g *Grant) { g.Version = 1 }, func(_ *Assistance, g *Grant) { g.ID = uuid.New() }, func(r *Assistance, g *Grant) { r.Scope.NeedID = uuid.New(); g.Scope = r.Scope }, func(r *Assistance, _ *Grant) { r.Lifecycle = StatusClosed },
	} {
		r, g := request, grant
		mutate(&r, &g)
		if _, err := a.Rebind(r, g); err == nil {
			t.Fatal("invalid scope transfer accepted")
		}
	}
}
