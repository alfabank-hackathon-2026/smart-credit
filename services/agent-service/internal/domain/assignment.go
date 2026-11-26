package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

type Assignment struct {
	History        []AssistanceMilestone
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
	case "CLIENT_CANCELLED", ReasonDraftDeleted, ReasonApplicationTerminal:
		a.Reason = closeReason
	case "NEED_COMPLETED":
		a.Reason = "REQUEST_CLOSED"
	default:
		return Assignment{}, ErrInvalidEvent
	}

	return a, nil
}

var ErrInvalidAssignment = errors.New("invalid assignment offer")

func OfferAssignment(id uuid.UUID, request Assistance, agentID uuid.UUID, now time.Time, ttl time.Duration) (Assignment, error) {
	if err := request.Validate(); err != nil {
		return Assignment{}, err
	}

	if id == uuid.Nil || agentID == uuid.Nil || request.Lifecycle != StatusOpen || now.IsZero() || ttl <= 0 {
		return Assignment{}, ErrInvalidAssignment
	}

	return Assignment{
		ID: id, AssistanceID: request.ID, RequestID: request.RequestID,
		OrgID: request.OrgID, Scope: request.Scope, RequestVersion: request.RequestVersion,
		AgentID: agentID, Version: 1, Status: "OFFERED", OfferedAt: now, ExpiresAt: now.Add(ttl),
	}, nil
}
