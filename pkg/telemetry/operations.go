package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

var (
	meter                = otel.Meter(scope)
	operationDuration, _ = meter.Float64Histogram("smartcredit.operation.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 20, 40, 60))
	operations, _ = meter.Int64Counter("smartcredit.operations")
)

func recordOperation(ctx context.Context, span trace.Span, started time.Time, kind, name string, err error) {
	outcome := outcomeSuccess
	if err != nil {
		outcome = outcomeError
		span.SetStatus(codes.Error, kind+" failed")
	}
	attrs := metric.WithAttributes(attribute.String("operation.kind", kind),
		attribute.String("operation.name", name), attribute.String("outcome", outcome))
	operations.Add(ctx, 1, attrs)
	operationDuration.Record(ctx, time.Since(started).Seconds(), attrs)
}
