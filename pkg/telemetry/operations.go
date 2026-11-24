package telemetry

import (
	"context"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var (
	meter                = otel.Meter(scope)
	operationDuration, _ = meter.Float64Histogram("smartcredit.operation.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 20, 40, 60))
	operations, _ = meter.Int64Counter("smartcredit.operations")
)

func GRPCClient(ctx context.Context, method string, request, reply any, conn *grpc.ClientConn,
	invoke grpc.UnaryInvoker, options ...grpc.CallOption,
) error {
	ctx, span := otel.Tracer(scope).Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	started := time.Now()
	if parent, state := TraceHeaders(ctx); parent != "" {
		md, _ := metadata.FromOutgoingContext(ctx)
		if md == nil {
			md = make(metadata.MD, 2)
		}
		md.Set(traceparentHeader, parent)
		md.Delete(tracestateHeader)
		if state != "" {
			md.Set(tracestateHeader, state)
		}
		ctx = metadata.NewOutgoingContext(ctx, md)
	}
	err := invoke(ctx, method, request, reply, conn, options...)
	recordRPC(ctx, span, method, "grpc.client", started, err)
	return err
}

func GRPCServer(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		ctx = WithTraceHeaders(ctx, first(md.Get(traceparentHeader)), first(md.Get(tracestateHeader)))
	}
	ctx, span := otel.Tracer(scope).Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	started := time.Now()
	response, err := handler(ctx, request)
	recordRPC(ctx, span, info.FullMethod, "grpc.server", started, err)
	return response, err
}

func first(values []string) string {
	if len(values) == 1 {
		return values[0]
	}
	return ""
}

func recordRPC(ctx context.Context, span trace.Span, method, kind string, started time.Time, err error) {
	code := status.Code(err)
	span.SetAttributes(attribute.Int("rpc.grpc.status_code", int(code)), attribute.String("rpc.system", "grpc"))
	recordOperation(ctx, span, started, kind, method, err)
}

func KafkaProducer(ctx context.Context, record *kgo.Record, eventID string, attempt int, publish func(context.Context, *kgo.Record) error) error {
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
	slog.Log(ctx, level, "Kafka publish attempted", "operation", "kafka.publish", "topic", record.Topic,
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

// Work records an independent span for one worker attempt. Idle polls are
// useful to pool metrics but are not counted as processed jobs.
func Work(ctx context.Context, name string, run func(context.Context) (bool, error)) (bool, error) {
	started := time.Now()
	ctx, span := otel.Tracer(scope).Start(ctx, name, trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()
	worked, err := run(ctx)
	if !worked && err == nil {
		span.SetAttributes(attribute.Bool("worker.idle", true))
		return false, nil
	}
	recordOperation(ctx, span, started, "worker", name, err)
	outcome := outcomeSuccess
	if err != nil {
		outcome = outcomeError
	}
	slog.Log(ctx, slog.LevelInfo, "worker attempt finished", "operation", name,
		"outcome", outcome, "duration_ms", time.Since(started).Milliseconds())
	return worked, err
}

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

// LinkCase connects an independent worker attempt to the command that
// scheduled the case without keeping that command's span open.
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
	slog.InfoContext(ctx, "case claimed for processing", "operation", "worker.claim", "application_id", applicationID)
}
