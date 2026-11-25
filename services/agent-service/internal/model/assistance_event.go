package model

import (
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type EventMetadata struct {
	ID            uuid.UUID
	PayloadHash   [32]byte
	CorrelationID string
	Traceparent   string
	Tracestate    string
}

type AssistanceEvent struct {
	Metadata EventMetadata
	Snapshot domain.Assistance
	Grant    *domain.Grant
}

type ReceiveOutcome string

const (
	OutcomeApplied   ReceiveOutcome = "applied"
	OutcomeDuplicate ReceiveOutcome = "duplicate"
	OutcomeSkipped   ReceiveOutcome = "skipped"
)
