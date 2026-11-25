package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

const (
	topic        = "client.events"
	pollInterval = 500 * time.Millisecond
	leasePeriod  = 30 * time.Second
)

type DB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type record struct {
	eventID                 uuid.UUID
	aggregateID             uuid.UUID
	aggregateVersion        int64
	payload                 []byte
	traceparent, tracestate string
	attempts                int
}

type Worker struct {
	db                DB
	client            *kgo.Client
	loanEventsEnabled bool
	assistance        bool
}

func New(db DB, brokers []string, loanEventsEnabled bool) (*Worker, error) {
	if db == nil || len(brokers) == 0 {
		return nil, errors.New("outbox database and Kafka brokers are required")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return nil, fmt.Errorf("create outbox Kafka producer: %w", err)
	}
	return &Worker{db: db, client: client, loanEventsEnabled: loanEventsEnabled}, nil
}

func (w *Worker) Close() {
	if w != nil && w.client != nil {
		w.client.Close()
	}
}

func (w Worker) RunAssistance(ctx context.Context, logger *slog.Logger) {
	w.assistance = true
	w.Run(ctx, logger)
}

func (w *Worker) streamTopic() string {
	if w.assistance {
		return "client.assistance.events"
	}
	return topic
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	for ctx.Err() == nil {
		published, err := w.publishOne(ctx, logger)
		if err != nil {
			logger.Error("client outbox relay failed", "topic", w.streamTopic(), "error", err)
			if !wait(ctx, pollInterval) {
				return
			}
			continue
		}
		if published {
			continue
		}
		if !wait(ctx, pollInterval) {
			return
		}
	}
}

func (w *Worker) publishOne(ctx context.Context, logger *slog.Logger) (bool, error) {
	item, err := w.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim outbox event: %w", err)
	}

	ctx = telemetry.WithTraceHeaders(ctx, item.traceparent, item.tracestate)
	record := &kgo.Record{Topic: w.streamTopic(), Key: []byte(item.aggregateID.String()), Value: item.payload}
	err = telemetry.KafkaProducer(ctx, logger, record, item.eventID.String(), item.attempts, func(ctx context.Context, record *kgo.Record) error {
		return w.client.ProduceSync(ctx, record).FirstErr()
	})
	if err != nil {
		return false, fmt.Errorf("publish event %s: %w", item.eventID, err)
	}
	mark := `
		UPDATE outbox
		SET published_at = now(), lease_until = NULL
		WHERE event_id = $1 AND published_at IS NULL`
	if w.assistance {
		mark = "UPDATE assistance_outbox SET published_at=now(),lease_until=NULL WHERE event_id=$1 AND published_at IS NULL"
	}
	if _, err := w.db.Exec(ctx, mark, item.eventID); err != nil {
		return false, fmt.Errorf("mark outbox event %s published: %w", item.eventID, err)
	}
	return true, nil
}

const claimTail = `
            )
          ORDER BY o.created_at, o.event_id
          LIMIT 1
          FOR UPDATE SKIP LOCKED
      )`

const claimClient = `
    WITH candidate AS (
        SELECT o.event_id FROM outbox o
        WHERE o.published_at IS NULL
          AND ($2::boolean OR o.aggregate_type = 'APPLICATION')
          AND (o.lease_until IS NULL OR o.lease_until < now())
          AND NOT EXISTS (
            SELECT 1 FROM outbox previous
            WHERE previous.aggregate_type = o.aggregate_type
              AND previous.aggregate_id = o.aggregate_id
              AND previous.published_at IS NULL
              AND previous.aggregate_version < o.aggregate_version` + claimTail + `
    UPDATE outbox o
    SET lease_until = now() + $1::interval, attempts = o.attempts + 1
    FROM candidate
    WHERE o.event_id = candidate.event_id
    RETURNING o.event_id, o.aggregate_id, o.aggregate_version, o.payload, o.traceparent, o.tracestate, o.attempts`

const claimAssistance = `
    WITH candidate AS (
        SELECT o.event_id FROM assistance_outbox o
        WHERE o.published_at IS NULL
          AND (o.lease_until IS NULL OR o.lease_until < now())
          AND NOT EXISTS (
            SELECT 1 FROM assistance_outbox previous
            WHERE previous.producer = o.producer
              AND previous.aggregate_type = o.aggregate_type
              AND previous.aggregate_id = o.aggregate_id
              AND previous.published_at IS NULL
              AND previous.aggregate_version < o.aggregate_version` + claimTail + `
    UPDATE assistance_outbox o
    SET lease_until = now() + $1::interval, attempts = o.attempts + 1
    FROM candidate
    WHERE o.event_id = candidate.event_id
    RETURNING o.event_id, o.aggregate_id, o.aggregate_version, o.payload,
      COALESCE(o.headers->>'traceparent',''), COALESCE(o.headers->>'tracestate',''), o.attempts`

func (w *Worker) claim(ctx context.Context) (record, error) {
	var row pgx.Row
	if w.assistance {
		row = w.db.QueryRow(ctx, claimAssistance, leasePeriod.String())
	} else {
		row = w.db.QueryRow(ctx, claimClient, leasePeriod.String(), w.loanEventsEnabled)
	}
	var item record
	err := row.Scan(&item.eventID, &item.aggregateID, &item.aggregateVersion, &item.payload, &item.traceparent, &item.tracestate, &item.attempts)
	return item, err
}

func wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
