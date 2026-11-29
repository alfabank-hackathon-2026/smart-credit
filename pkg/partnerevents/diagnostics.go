package partnerevents

import (
	"context"
	"errors"
	"log/slog"
)

// Keep the stage and technical envelope identifiers without exposing the payload
// or error text. Unwrap preserves typed SQL/Kafka codes for telemetry filtering.
type outboxError struct {
	operation, eventID, topic string
	cause                     error
}

func (e *outboxError) Error() string { return e.operation + " failed" }
func (e *outboxError) Unwrap() error { return e.cause }
func (e *outboxError) logAttrs() []slog.Attr {
	attrs := []slog.Attr{slog.String("operation", e.operation), slog.Any("error", e.cause)}
	if e.eventID != "" {
		attrs = append(attrs, slog.String("event_id", e.eventID))
	}
	if e.topic != "" {
		attrs = append(attrs, slog.String("topic", e.topic))
	}
	switch {
	case errors.Is(e.cause, context.DeadlineExceeded):
		attrs = append(attrs, slog.String("code", "DEADLINE_EXCEEDED"))
	case errors.Is(e.cause, context.Canceled):
		attrs = append(attrs, slog.String("code", "CANCELED"))
	}
	return attrs
}
