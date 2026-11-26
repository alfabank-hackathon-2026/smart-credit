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

// ValidateSnapshot checks the two authoritative B1 snapshots without equating
// assistance event, request, assignment or grant versions.
func (g Grant) ValidateSnapshot(request Assistance) error {
	if g.ID == uuid.Nil || g.AssignmentID == uuid.Nil || g.AgentID == uuid.Nil ||
		g.Version <= 0 || g.ActivatedAt.IsZero() || g.ActivatedAt.Before(request.CreatedAt) ||
		g.AssistanceID != request.ID || g.RequestID != request.RequestID || g.OrgID != request.OrgID ||
		g.Scope.NeedID != request.Scope.NeedID || !sameApplication(g.Scope, request.Scope) {
		return ErrInvalidEvent
	}
	if request.Lifecycle == StatusOpen && g.Status == StatusActive {
		return nil
	}
	if request.Lifecycle == StatusClosed && g.Status == "REVOKED" && request.ClosedAt != nil &&
		!g.ActivatedAt.After(*request.ClosedAt) {
		return nil
	}
	return ErrInvalidEvent
}

// ValidateGrantEvent binds B1's grant to the local attempt, including historical
// attempts. Closing increments request_version in B1; activation must match it exactly.
func (a Assignment) ValidateGrantEvent(request Assistance, grant Grant) error {
	if a.Status == StatusActive && request.Lifecycle == StatusOpen && request.RequestVersion > a.RequestVersion {
		_, err := a.Rebind(request, grant)
		return err
	}
	if request.Lifecycle == StatusClosed && request.RequestVersion > a.RequestVersion && request.Scope.NeedID == a.Scope.NeedID {
		a.Scope = request.Scope
		a.RequestVersion = request.RequestVersion
	}
	identity := grant
	identity.Status = StatusActive
	if err := identity.Validate(a); err != nil {
		return ErrEventConflict
	}
	if request.RequestVersion < a.RequestVersion ||
		(request.Lifecycle == StatusOpen && request.RequestVersion != a.RequestVersion) {
		return ErrEventConflict
	}
	if a.GrantID != nil && *a.GrantID != grant.ID {
		return ErrEventConflict
	}
	if a.GrantVersion != nil {
		if grant.Version < *a.GrantVersion {
			return nil
		}
		if a.Status == StatusActive && grant.Status == "REVOKED" && grant.Version == *a.GrantVersion {
			return ErrEventConflict
		}
		if a.Status == StatusActive && grant.Status == StatusActive && grant.Version != *a.GrantVersion {
			return ErrEventConflict
		}
	}
	if a.Status == StatusOffered || a.Status == StatusDeclined || a.Status == StatusExpired {
		return ErrEventConflict
	}
	return nil
}

// Rebind preserves one active assignment and its capacity slot while B1 moves
// the explicitly confirmed assistance to a new application of the same need.
func (a Assignment) Rebind(request Assistance, grant Grant) (Assignment, error) {
	if a.Status != StatusActive || request.Lifecycle != StatusOpen || request.RequestVersion <= a.RequestVersion || a.GrantID == nil || *a.GrantID != grant.ID || a.GrantVersion == nil || grant.Version <= *a.GrantVersion || a.Scope.NeedID != request.Scope.NeedID || request.Scope.ApplicationID == nil {
		return Assignment{}, ErrEventConflict
	}
	updated := a
	updated.Scope = request.Scope
	updated.RequestVersion = request.RequestVersion
	if err := grant.Validate(updated); err != nil {
		return Assignment{}, ErrEventConflict
	}
	updated.GrantVersion = &grant.Version
	updated.Version++
	return updated, nil
}
