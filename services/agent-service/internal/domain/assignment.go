package domain

import (
	"time"

	"github.com/google/uuid"
)

type Assignment struct {
	ID             uuid.UUID
	AssistanceID   uuid.UUID
	RequestID      uuid.UUID
	OrgID          uuid.UUID
	Scope          Scope
	RequestVersion int64
	AgentID        uuid.UUID
	Version        int64
	Status         string
	OfferedAt      time.Time
	ExpiresAt      time.Time
	GrantID        *uuid.UUID
	GrantVersion   *int64
	Reason         string
}

func (a Assignment) Close(closeReason string) (Assignment, error) {
	switch a.Status {
	case "OFFERED", "PENDING_ACTIVATION", "ACTIVE":
	default:
		return Assignment{}, ErrEventConflict
	}
	a.Status = StatusClosed
	a.Version++
	switch closeReason {
	case "CLIENT_CANCELLED", "DRAFT_DELETED", "APPLICATION_TERMINAL":
		a.Reason = closeReason
	case "NEED_COMPLETED":
		a.Reason = "REQUEST_CLOSED"
	default:
		return Assignment{}, ErrInvalidEvent
	}

	return a, nil
}
