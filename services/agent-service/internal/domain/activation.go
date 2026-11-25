package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	ReasonDraftDeleted       = "DRAFT_DELETED"
	StatusActive             = "ACTIVE"
	StatusActivationRejected = "ACTIVATION_REJECTED"
	ReasonRequestClosed      = "REQUEST_CLOSED"
	ReasonScopeChanged       = "SCOPE_CHANGED"
)

var (
	ErrActivationUnavailable = errors.New("activation unavailable")
	ErrInvalidGrant          = errors.New("invalid activation grant")
	ErrActivationLeaseLost   = errors.New("activation lease lost")
	ErrActivationUnresolved  = errors.New("activation refusal requires a contract decision")
)

type Grant struct {
	ID           uuid.UUID
	Version      int64
	AssistanceID uuid.UUID
	RequestID    uuid.UUID
	AssignmentID uuid.UUID
	AgentID      uuid.UUID
	OrgID        uuid.UUID
	Scope        Scope
	Status       string
	ActivatedAt  time.Time
}

func (g Grant) Validate(a Assignment) error {
	if g.ID == uuid.Nil || g.Version < 1 || g.Status != StatusActive || g.ActivatedAt.IsZero() ||
		g.AssignmentID != a.ID || g.AgentID != a.AgentID || g.AssistanceID != a.AssistanceID ||
		g.RequestID != a.RequestID || g.OrgID != a.OrgID || g.Scope.NeedID != a.Scope.NeedID ||
		!sameApplication(g.Scope, a.Scope) {
		return ErrInvalidGrant
	}

	return nil
}

func (a Assignment) Activate(request Assistance, grant Grant) (Assignment, error) {
	if a.Status != StatusPendingActivation {
		return Assignment{}, ErrAssignmentStateConflict
	}

	if request.Lifecycle != StatusOpen {
		return Assignment{}, ErrRequestClosed
	}

	if a.AssistanceID != request.ID || a.RequestID != request.RequestID ||
		a.RequestVersion != request.RequestVersion || a.OrgID != request.OrgID ||
		a.Scope.NeedID != request.Scope.NeedID || !sameApplication(a.Scope, request.Scope) {
		return Assignment{}, ErrScopeChanged
	}

	if err := grant.Validate(a); err != nil {
		return Assignment{}, err
	}
	a.Status = StatusActive
	a.Version++
	a.GrantID, a.GrantVersion = &grant.ID, &grant.Version
	return a, nil
}

func (a Assignment) RejectActivation(reason string) (Assignment, error) {
	if a.Status != StatusPendingActivation {
		return Assignment{}, ErrAssignmentStateConflict
	}
	switch reason {
	case ReasonRequestClosed, ReasonScopeChanged, ReasonDraftDeleted:
	default:
		return Assignment{}, ErrInvalidAssignmentCommand
	}
	a.Status = StatusActivationRejected
	a.Reason = reason
	a.Version++
	return a, nil
}
