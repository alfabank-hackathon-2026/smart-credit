package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/twmb/franz-go/pkg/kerr"
	"go.opentelemetry.io/otel/trace"
)

const logMethod = "method"

type logHandler struct {
	next  slog.Handler
	level slog.Level
}

func NewLogHandler(next slog.Handler) slog.Handler {
	return logHandler{next: next}
}

func (h logHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.level && h.next.Enabled(ctx, level)
}

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	clean := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		clean.AddAttrs(sanitizeLogAttribute(attr)...)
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
		safe = append(safe, sanitizeLogAttribute(attr)...)
	}
	return logHandler{next: h.next.WithAttrs(safe), level: h.level}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{next: h.next.WithGroup(name), level: h.level}
}

func sanitizeLogAttribute(attr slog.Attr) []slog.Attr {
	switch {
	case attr.Key == "error":
		return safeErrorAttrs(attr.Value.Resolve().Any())
	case attr.Key == logMethod:
		return []slog.Attr{slog.String(logMethod, httpMethod(attr.Value.String()))}
	case allowedLogAttribute(attr.Key):
		return []slog.Attr{normalizeLogAttribute(attr)}
	default:
		return nil
	}
}

// Report the causes rather than wrapper types, without exposing error messages.
// Joined errors retain each distinct cause type in traversal order.
func concreteErrorTypes(err error) string {
	var types []string
	var visit func(error)
	visit = func(err error) {
		if err == nil {
			return
		}
		switch wrapped := err.(type) {
		case interface{ Unwrap() []error }:
			if children := wrapped.Unwrap(); len(children) > 0 {
				for _, child := range children {
					visit(child)
				}
				return
			}
		case interface{ Unwrap() error }:
			if cause := wrapped.Unwrap(); cause != nil {
				visit(cause)
				return
			}
		}
		name := fmt.Sprintf("%T", err)
		if !slices.Contains(types, name) {
			types = append(types, name)
		}
	}
	visit(err)
	return strings.Join(types, ", ")
}

func allowedLogAttribute(key string) bool {
	switch key {
	case "service.name", "service.version", "environment", "operation", "outcome",
		"sqlstate", "kafka_code", "request_format", "required_field_count", "required_document_count", "requirement_count", "component", "entity", "request_id", "stack", logMethod, "route", "status", "duration", "duration_ms", "application_id", "case_id",
		"event_id", "aggregate_id", "assignment_id", "assistance_id", "correlation_id", "change_set_id", "topic", "partition", "offset", "attempt", "code":
		return true
	default:
		return false
	}
}

func ParseLogLevel(value string) (slog.Level, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "INFO":
		return slog.LevelInfo, nil
	case "DEBUG":
		return slog.LevelDebug, nil
	case "WARN":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be DEBUG, INFO, WARN or ERROR; got %q", value)
	}
}

// Preserve Stringer identifiers (notably uuid.UUID) across stdout and OTLP.
// The OTLP slog bridge otherwise turns UUID arrays into byte-array values.
func normalizeLogAttribute(attr slog.Attr) slog.Attr {
	if attr.Value.Kind() == slog.KindAny {
		if value, ok := attr.Value.Any().(fmt.Stringer); ok {
			return slog.String(attr.Key, fmt.Sprint(value))
		}
	}
	return attr
}

// Extract only typed protocol codes. Error messages and database details can
// contain SQL parameters, credentials or client data and must never be logged.
func safeErrorAttrs(value any) []slog.Attr {
	err, ok := value.(error)
	if !ok || err == nil {
		return nil
	}
	attrs := []slog.Attr{slog.String("error_type", concreteErrorTypes(err))}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg != nil {
		attrs = append(attrs, slog.String("sqlstate", pg.Code))
	}
	var kafka *kerr.Error
	if errors.As(err, &kafka) && kafka != nil {
		attrs = append(attrs, slog.Int("kafka_code", int(kafka.Code)))
	}
	return attrs
}
