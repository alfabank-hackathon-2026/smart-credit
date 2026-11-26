package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInvalidEvent  = errors.New("invalid assistance event")
	ErrEventConflict = errors.New("assistance event conflicts with persisted identity or version")
)

const (
	StatusOpen   = "OPEN"
	StatusClosed = "CLOSED"
)

type Scope struct {
	NeedID        uuid.UUID
	ApplicationID *uuid.UUID
}

type Assistance struct {
	Milestones         []AssistanceMilestone `json:"milestones,omitempty"`
	ID                 uuid.UUID
	RequestID          uuid.UUID
	OrgID              uuid.UUID
	Scope              Scope
	RequestVersion     int64
	ConsentVersion     int64
	ClientEventVersion int64
	Lifecycle          string
	CreatedAt          time.Time
	ClosedAt           *time.Time
	CloseReason        *string
}

func (a Assistance) Validate() error {
	if a.ID == uuid.Nil || a.RequestID == uuid.Nil || a.OrgID == uuid.Nil || a.Scope.NeedID == uuid.Nil ||
		(a.Scope.ApplicationID != nil && *a.Scope.ApplicationID == uuid.Nil) ||
		a.RequestVersion <= 0 || a.ConsentVersion <= 0 || a.ClientEventVersion <= 0 || a.CreatedAt.IsZero() {
		return ErrInvalidEvent
	}
	for _, m := range a.Milestones {
		if err := m.Validate(a.CreatedAt); err != nil {
			return err
		}
	}
	switch a.Lifecycle {
	case StatusOpen:
		if a.ClosedAt != nil || a.CloseReason != nil {
			return ErrInvalidEvent
		}
	case StatusClosed:
		if a.ClosedAt == nil || a.ClosedAt.IsZero() || a.ClosedAt.Before(a.CreatedAt) || a.CloseReason == nil {
			return ErrInvalidEvent
		}
		switch *a.CloseReason {
		case "CLIENT_CANCELLED", ReasonDraftDeleted, "NEED_COMPLETED", ReasonApplicationTerminal:
		default:
			return ErrInvalidEvent
		}
	default:
		return ErrInvalidEvent
	}

	return nil
}

func (a Assistance) CanReplace(current Assistance) (bool, error) {
	if a.ID != current.ID || a.RequestID != current.RequestID || a.OrgID != current.OrgID ||
		a.Scope.NeedID != current.Scope.NeedID || !a.CreatedAt.Equal(current.CreatedAt) {
		return false, ErrEventConflict
	}

	if a.ClientEventVersion <= current.ClientEventVersion || (current.Lifecycle == StatusClosed && a.Lifecycle == StatusOpen) {
		return false, nil
	}

	if a.RequestVersion < current.RequestVersion || a.ConsentVersion < current.ConsentVersion {
		return false, ErrEventConflict
	}

	if !sameApplication(a.Scope, current.Scope) && a.RequestVersion <= current.RequestVersion {
		return false, ErrEventConflict
	}

	return true, nil
}

func sameApplication(a, b Scope) bool {
	if a.ApplicationID == nil || b.ApplicationID == nil {
		return a.ApplicationID == nil && b.ApplicationID == nil
	}

	return *a.ApplicationID == *b.ApplicationID
}
