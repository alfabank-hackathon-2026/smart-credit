package telemetry

import (
	"context"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

func KafkaProducer(ctx context.Context, logger *slog.Logger, record *kgo.Record, eventID string, attempt int, publish func(context.Context, *kgo.Record) error) error {
	started := time.Now()
	ctx, span := otel.Tracer(scope).Start(ctx, record.Topic+" publish", trace.WithSpanKind(trace.SpanKindProducer))
	defer span.End()
	parent, state := TraceHeaders(ctx)
	if parent != "" {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: traceparentHeader, Value: []byte(parent)})
	}
	if state != "" {
		record.Headers = append(record.Headers, kgo.RecordHeader{Key: tracestateHeader, Value: []byte(state)})
	}
	err := publish(ctx, record)
	recordOperation(ctx, span, started, "kafka.publish", record.Topic, err)
	outcome, level := outcomeSuccess, slog.LevelInfo
	if err != nil {
		outcome, level = outcomeError, slog.LevelError
	}
	logger.Log(ctx, level, "Kafka publish attempted", "component", "producer", "entity", "event", "operation", "kafka.publish", "topic", record.Topic,
		"event_id", eventID, "attempt", attempt, "outcome", outcome, "duration_ms", time.Since(started).Milliseconds())
	return err
}

func KafkaContext(ctx context.Context, record *kgo.Record) context.Context {
	carrier := make(map[string]string, 2)
	for _, header := range record.Headers {
		switch header.Key {
		case traceparentHeader, tracestateHeader:
			carrier[header.Key] = string(header.Value)
		}
	}
	return WithTraceHeaders(ctx, carrier[traceparentHeader], carrier[tracestateHeader])
}

func KafkaConsumer(ctx context.Context, record *kgo.Record) (context.Context, func(error)) {
	started := time.Now()
	ctx, span := otel.Tracer(scope).Start(KafkaContext(ctx, record), record.Topic+" process", trace.WithSpanKind(trace.SpanKindConsumer))
	return ctx, func(err error) {
		defer span.End()
		recordOperation(ctx, span, started, "kafka.process", record.Topic, err)
	}
}
