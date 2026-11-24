package model

import (
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type QueuedAssistance struct {
	Request domain.Assistance
	Now     time.Time
}

type AgentSlot struct {
	AgentID uuid.UUID
	Number  int
}
