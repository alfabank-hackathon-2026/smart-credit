package domain

import (
	"time"

	"github.com/google/uuid"
)

const ReasonApplicationTerminal = "APPLICATION_TERMINAL"

type AssistanceMilestone struct {
	Stage         string     `json:"stage"`
	ApplicationID uuid.UUID  `json:"application_id"`
	ResourceID    uuid.UUID  `json:"resource_id"`
	AgentID       uuid.UUID  `json:"agent_id"`
	AssignmentID  uuid.UUID  `json:"assignment_id"`
	GrantID       uuid.UUID  `json:"grant_id"`
	GrantVersion  int64      `json:"grant_version"`
	ConfirmedBy   *uuid.UUID `json:"confirmed_by,omitempty"`
	OccurredAt    time.Time  `json:"occurred_at"`
}

func (m AssistanceMilestone) Validate(created time.Time) error {
	if m.ApplicationID == uuid.Nil || m.ResourceID == uuid.Nil || m.AgentID == uuid.Nil || m.AssignmentID == uuid.Nil || m.GrantID == uuid.Nil || m.GrantVersion < 1 || m.OccurredAt.IsZero() || m.OccurredAt.Before(created) || m.ConfirmedBy != nil && *m.ConfirmedBy == uuid.Nil {
		return ErrInvalidEvent
	}
	switch m.Stage {
	case "RECOMMENDATION_ACCEPTED", "PACKAGE_APPLIED", "APPLICATION_SUBMITTED", "INFO_PROVIDED", "APPLICATION_DISBURSED", "APPLICATION_REJECTED", ReasonApplicationTerminal:
		return nil
	}
	return ErrInvalidEvent
}
