package telemetry

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type PostgresTracer struct{}

type (
	queryStartKey   struct{}
	acquireStartKey struct{}
	queryOperation  struct {
		begin time.Time
		name  string
		span  trace.Span
	}
)

func (PostgresTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	begin := time.Now()
	statement := strings.TrimSpace(data.SQL)
	if separator := strings.IndexFunc(statement, unicode.IsSpace); separator >= 0 {
		statement = statement[:separator]
	}
	name := strings.ToUpper(statement)
	switch name {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "WITH", "BEGIN", "COMMIT", "ROLLBACK":
	default:
		name = "OTHER"
	}
	span := trace.SpanFromContext(context.Background())
	if trace.SpanContextFromContext(ctx).IsValid() {
		ctx, span = otel.Tracer(scope).Start(ctx, "postgresql "+name, trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attribute.String("db.system.name", "postgresql"), attribute.String("db.operation.name", name)))
	}
	return context.WithValue(ctx, queryStartKey{}, queryOperation{begin: begin, name: name, span: span})
}

func (PostgresTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	operation := ctx.Value(queryStartKey{}).(queryOperation)
	defer operation.span.End()
	recordOperation(ctx, operation.span, operation.begin, "db.query", operation.name, data.Err)
}

func (PostgresTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return context.WithValue(ctx, acquireStartKey{}, time.Now())
}

func (PostgresTracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	recordOperation(ctx, trace.SpanFromContext(context.Background()),
		ctx.Value(acquireStartKey{}).(time.Time), "db.pool", "acquire", data.Err)
}

func ObservePool(pool *pgxpool.Pool) func() {
	connections, err := meter.Int64ObservableGauge("smartcredit.db.pool.connections")
	metricError(err)
	if err != nil {
		return func() {}
	}
	registration, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		stats := pool.Stat()
		observer.ObserveInt64(connections, int64(stats.AcquiredConns()), metric.WithAttributes(attribute.String("state", "in_use")))
		observer.ObserveInt64(connections, int64(stats.IdleConns()), metric.WithAttributes(attribute.String("state", "idle")))
		observer.ObserveInt64(connections, int64(stats.MaxConns()), metric.WithAttributes(attribute.String("state", "limit")))
		return nil
	}, connections)
	metricError(err)
	if err != nil {
		return func() {}
	}
	return func() { _ = registration.Unregister() }
}
