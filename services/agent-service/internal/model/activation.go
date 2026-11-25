package model

import (
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type ActivationJob struct {
	Assignment domain.Assignment
	Key        uuid.UUID
	Attempts   int
	LeaseUntil time.Time
	Metadata   EventMetadata
}

// ActivationRefusal contains only a validated, allowlisted remote error code.
// Unknown business errors must not invent a transition or release a slot.
type ActivationRefusal struct {
	Code   string
	Reason string
}

func (e *ActivationRefusal) Error() string { return "activation refused: " + e.Code }
