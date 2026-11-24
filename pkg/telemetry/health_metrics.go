package telemetry

import (
	"context"
	"math"
	"os"
	runtimemetrics "runtime/metrics"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sys/unix"
)

var (
	kafkaLag, _    = meter.Int64Gauge("smartcredit.kafka.observed.lag")
	transitions, _ = meter.Int64Counter("smartcredit.credit.transitions")
	processStart   = time.Now()
)

// ObserveKafkaLag reports the last observed difference between the fetched
// high watermark and the successfully committed offset for a partition.
func ObserveKafkaLag(ctx context.Context, topic string, partition int32, lag int64) {
	kafkaLag.Record(ctx, max(0, lag),
		metric.WithAttributes(attribute.String("topic", topic), attribute.Int64("partition", int64(partition))))
}

func ObserveCreditTransition(ctx context.Context, publicStatus string) {
	transitions.Add(ctx, 1, metric.WithAttributes(attribute.String("state", publicStatus)))
}

func ObserveDatabase(pool *pgxpool.Pool, bank bool) func() {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}
	}
	pending, _ := meter.Int64ObservableGauge("smartcredit.outbox.pending")
	retries, _ := meter.Int64ObservableGauge("smartcredit.outbox.retrying")
	oldest, _ := meter.Float64ObservableGauge("smartcredit.outbox.oldest.age", metric.WithUnit("s"))
	locks, _ := meter.Int64ObservableGauge("smartcredit.db.waiting.locks")
	states, _ := meter.Int64ObservableGauge("smartcredit.credit.cases")
	stateAge, _ := meter.Float64ObservableGauge("smartcredit.credit.stage.oldest.age", metric.WithUnit("s"))

	registration, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var count, retrying, waiting int64
		var seconds float64
		const outbox = `SELECT count(*), count(*) FILTER (WHERE attempts > 1),
		    COALESCE(EXTRACT(EPOCH FROM now() - min(created_at))::float8, 0)
		    FROM outbox WHERE published_at IS NULL`
		if err := pool.QueryRow(ctx, outbox).Scan(&count, &retrying, &seconds); err == nil {
			observer.ObserveInt64(pending, count)
			observer.ObserveInt64(retries, retrying)
			observer.ObserveFloat64(oldest, max(0, seconds))
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
		    WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err == nil {
			observer.ObserveInt64(locks, waiting)
		}
		if !bank {
			return nil
		}
		rows, err := pool.Query(ctx, `SELECT status, count(*),
		    EXTRACT(EPOCH FROM now() - min(updated_at))::float8 FROM cases GROUP BY status`)
		if err != nil {
			return nil
		}
		defer rows.Close()
		for rows.Next() {
			var state string
			if err := rows.Scan(&state, &count, &seconds); err != nil {
				return nil
			}
			attrs := metric.WithAttributes(attribute.String("state", state))
			observer.ObserveInt64(states, count, attrs)
			observer.ObserveFloat64(stateAge, max(0, seconds), attrs)
		}
		return nil
	}, pending, retries, oldest, locks, states, stateAge)
	metricError(err)
	if err != nil {
		return func() {}
	}
	return func() { _ = registration.Unregister() }
}

func observeProcess(meter metric.Meter) {
	cpu, _ := meter.Float64ObservableCounter("smartcredit.process.cpu.time", metric.WithUnit("s"))
	memory, _ := meter.Int64ObservableGauge("smartcredit.process.memory.rss", metric.WithUnit("By"))
	start, _ := meter.Int64ObservableGauge("smartcredit.process.start.time", metric.WithUnit("s"))
	heap, _ := meter.Int64ObservableGauge("smartcredit.process.memory.heap", metric.WithUnit("By"))
	_, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		var usage unix.Rusage
		if unix.Getrusage(unix.RUSAGE_SELF, &usage) == nil {
			elapsed := usage.Utime.Nano() + usage.Stime.Nano()
			observer.ObserveFloat64(cpu, time.Duration(elapsed).Seconds())
		}
		if status, err := os.ReadFile("/proc/self/status"); err == nil {
			_, rss, found := strings.Cut(string(status), "\nVmRSS:")
			if fields := strings.Fields(rss); found && len(fields) > 0 {
				if kibibytes, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
					observer.ObserveInt64(memory, kibibytes*1024)
				}
			}
		}
		samples := [1]runtimemetrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		runtimemetrics.Read(samples[:])
		if allocated := samples[0].Value.Uint64(); allocated <= math.MaxInt64 {
			observer.ObserveInt64(heap, int64(allocated))
		}
		observer.ObserveInt64(start, processStart.Unix())
		return nil
	}, cpu, memory, heap, start)
	metricError(err)
}
