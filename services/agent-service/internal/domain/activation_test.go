package domain

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func activationFixture() (Assignment, Assistance, Grant) {
	a := Assignment{
		ID: uuid.New(), AssistanceID: uuid.New(), RequestID: uuid.New(), AgentID: uuid.New(), OrgID: uuid.New(),
		RequestVersion: 1, Version: 2, Scope: Scope{NeedID: uuid.New()}, Status: StatusPendingActivation,
		ExpiresAt: time.Now().Add(-time.Hour),
	}
	request := Assistance{
		ID: a.AssistanceID, RequestID: a.RequestID, OrgID: a.OrgID, Scope: a.Scope,
		RequestVersion: a.RequestVersion, Lifecycle: StatusOpen,
	}
	grant := Grant{
		ID: uuid.New(), Version: 1, AssistanceID: a.AssistanceID, RequestID: a.RequestID,
		AssignmentID: a.ID, AgentID: a.AgentID, OrgID: a.OrgID, Scope: a.Scope, Status: StatusActive, ActivatedAt: time.Now(),
	}
	return a, request, grant
}

func TestActivateAssignment(t *testing.T) {
	a, request, grant := activationFixture()
	result, err := a.Activate(request, grant)
	if err != nil || result.Status != StatusActive || result.Version != 3 || *result.GrantID != grant.ID || *result.GrantVersion != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	for _, status := range []string{StatusOffered, StatusClosed, StatusActive, StatusActivationRejected} {
		a.Status = status
		if _, err := a.Activate(request, grant); !errors.Is(err, ErrAssignmentStateConflict) {
			t.Fatal(err)
		}
	}
	a.Status = StatusPendingActivation
	request.Lifecycle = StatusClosed
	if _, err := a.Activate(request, grant); !errors.Is(err, ErrRequestClosed) {
		t.Fatal(err)
	}
	request.Lifecycle = StatusOpen
	request.RequestVersion++
	if _, err := a.Activate(request, grant); !errors.Is(err, ErrScopeChanged) {
		t.Fatal(err)
	}
}

func TestRejectActivation(t *testing.T) {
	for _, reason := range []string{ReasonRequestClosed, ReasonScopeChanged, "DRAFT_DELETED"} {
		a, _, _ := activationFixture()
		result, err := a.RejectActivation(reason)
		if err != nil || result.Status != StatusActivationRejected || result.Reason != reason || result.Version != 3 {
			t.Fatalf("%+v %v", result, err)
		}
		if _, err := result.RejectActivation(reason); !errors.Is(err, ErrAssignmentStateConflict) {
			t.Fatal(err)
		}
	}
	a, _, _ := activationFixture()
	if _, err := a.RejectActivation("VERSION_CONFLICT"); !errors.Is(err, ErrInvalidAssignmentCommand) {
		t.Fatal(err)
	}
}
