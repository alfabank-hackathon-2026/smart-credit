package model

import (
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type AssignmentCursor struct {
	OfferedAt time.Time `json:"offered_at"`
	ID        uuid.UUID `json:"id"`
	AgentID   uuid.UUID `json:"agent_id"`
	Status    string    `json:"status"`
}

type AssignmentFilter struct {
	AgentID uuid.UUID
	Status  string
	After   *AssignmentCursor
	Limit   int
}

type AssignmentPage struct {
	Items      []domain.Assignment
	NextCursor *string
}
