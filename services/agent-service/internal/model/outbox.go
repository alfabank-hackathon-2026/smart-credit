package model

import (
	"time"

	"github.com/google/uuid"
)

type OutboxEvent struct {
	ID               uuid.UUID
	Topic            string
	AggregateID      uuid.UUID
	AggregateVersion int64
	Payload          []byte
	LeaseUntil       time.Time
	Attempts         int
	Traceparent      string
	Tracestate       string
}
