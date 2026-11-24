package telemetry

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

// Only identifiers and bounded operational attributes are emitted. In
// particular, wrapped errors can contain SQL parameters or upstream payloads.
type logHandler struct {
	next slog.Handler
}

func NewLogHandler(next slog.Handler) slog.Handler {
	return logHandler{next: next}
}

func (h logHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	clean := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		switch {
		case attr.Key == "error":
			clean.AddAttrs(slog.String("error_type", fmt.Sprintf("%T", attr.Value.Any())))
		case attr.Key == "method":
			clean.AddAttrs(slog.String("method", httpMethod(attr.Value.String())))
		case allowedLogAttribute(attr.Key):
			clean.AddAttrs(attr)
		}
		return true
	})
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		clean.AddAttrs(slog.String("trace_id", span.TraceID().String()), slog.String("span_id", span.SpanID().String()))
	}
	return h.next.Handle(ctx, clean)
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	safe := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		if allowedLogAttribute(attr.Key) {
			safe = append(safe, attr)
		}
	}
	return logHandler{next: h.next.WithAttrs(safe)}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{next: h.next.WithGroup(name)}
}

func allowedLogAttribute(key string) bool {
	switch key {
	case "service.name", "service.version", "environment", "operation", "outcome",
		"method", "route", "status", "duration", "duration_ms", "application_id", "case_id",
		"event_id", "aggregate_id", "assignment_id", "change_set_id", "topic", "partition", "offset", "attempt", "code":
		return true
	default:
		return false
	}
}
