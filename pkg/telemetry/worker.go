package telemetry

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func Work(ctx context.Context, logger *slog.Logger, name string, run func(context.Context) (bool, error)) (bool, error) {
	started := time.Now()
	ctx, span := otel.Tracer(scope).Start(ctx, name, trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()
	worked, err := run(ctx)
	if !worked && err == nil {
		span.SetAttributes(attribute.Bool("worker.idle", true))
		return false, nil
	}
	recordOperation(ctx, span, started, "worker", name, err)
	logger = logger.With("component", "worker", "operation", name, "duration_ms", time.Since(started).Milliseconds())
	if err != nil {
		logger.ErrorContext(ctx, "worker attempt finished", "outcome", outcomeError, "error", err)
	} else {
		logger.InfoContext(ctx, "worker attempt finished", "outcome", outcomeSuccess)
	}
	return worked, err
}

func LinkCase(ctx context.Context, applicationID, parent, state string) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(attribute.String("application.id", applicationID))
	linked := trace.SpanContextFromContext(WithTraceHeaders(context.Background(), parent, state))
	if linked.IsValid() {
		span.AddLink(trace.Link{SpanContext: linked})
	}
	span.AddEvent("case claimed for processing")
}
