package model

import (
	"time"

	"github.com/google/uuid"
)

type CoinEntry struct {
	ID            uuid.UUID `json:"id"`
	AssistanceID  uuid.UUID `json:"assistance_id"`
	ApplicationID uuid.UUID `json:"application_id"`
	Stage         string    `json:"stage"`
	Amount        int       `json:"amount"`
	Reason        string    `json:"reason"`
	RuleVersion   int       `json:"rule_version"`
	OccurredAt    time.Time `json:"occurred_at"`
}

type CoinPage struct {
	Balance int64
	Entries []CoinEntry
	Next    *string
}
