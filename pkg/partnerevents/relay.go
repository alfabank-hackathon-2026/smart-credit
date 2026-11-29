// Package partnerevents delivers protobuf partner events with transactional inbox/outbox.
package partnerevents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

const Schema = `CREATE TABLE IF NOT EXISTS partner_event_inbox(event_id text PRIMARY KEY,payload_hash bytea NOT NULL,received_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS partner_event_outbox(id bigserial PRIMARY KEY,event_id text UNIQUE NOT NULL,topic text NOT NULL,aggregate_id text NOT NULL,payload bytea NOT NULL,published_at timestamptz,created_at timestamptz NOT NULL DEFAULT now());`

type Queryer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}
type Apply func(context.Context, pgx.Tx, *partnerpb.PartnerEvent) error

func Enqueue(ctx context.Context, q Queryer, topic string, e *partnerpb.PartnerEvent) error {
	if e == nil || e.EventId == "" || e.AggregateId == "" || e.AggregateVersion < 1 || e.OccurredAt == nil || e.OccurredAt.CheckValid() != nil {
		return errors.New("invalid partner event envelope")
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `INSERT INTO partner_event_outbox(event_id,topic,aggregate_id,payload) VALUES($1,$2,$3,$4)
 ON CONFLICT(event_id) DO UPDATE SET event_id=EXCLUDED.event_id
 WHERE partner_event_outbox.topic=EXCLUDED.topic AND partner_event_outbox.aggregate_id=EXCLUDED.aggregate_id AND partner_event_outbox.payload=EXCLUDED.payload`, e.EventId, topic, e.AggregateId, b)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("partner outbox event identity conflict")
	}
	return nil
}

// Receive commits the economic fact and inbox record together.
func Receive(ctx context.Context, db *pgxpool.Pool, e *partnerpb.PartnerEvent, apply Apply) error {
	if e == nil || e.EventId == "" || e.AggregateId == "" || e.AggregateVersion < 1 || e.OccurredAt == nil || e.OccurredAt.CheckValid() != nil {
		return errors.New("invalid partner event envelope")
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(b)
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `INSERT INTO partner_event_inbox(event_id,payload_hash) VALUES($1,$2) ON CONFLICT DO NOTHING`, e.EventId, hash[:])
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var old []byte
		if err = tx.QueryRow(ctx, `SELECT payload_hash FROM partner_event_inbox WHERE event_id=$1`, e.EventId).Scan(&old); err != nil {
			return err
		}
		if !bytes.Equal(old, hash[:]) {
			return errors.New("partner event identity conflict")
		}
		return tx.Commit(ctx)
	}
	if err = apply(ctx, tx, e); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type Relay struct {
	db     *pgxpool.Pool
	client *kgo.Client
	apply  Apply
}

func New(db *pgxpool.Pool, brokers []string, group string, topics []string, apply Apply) (*Relay, error) {
	if db == nil || len(brokers) == 0 || group == "" || len(topics) == 0 || apply == nil {
		return nil, errors.New("partner relay dependencies required")
	}
	c, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(topics...), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	if err != nil {
		return nil, err
	}
	return &Relay{db: db, client: c, apply: apply}, nil
}

func (r *Relay) Close() {
	if r != nil {
		r.client.CloseAllowingRebalance()
	}
}

func (r *Relay) Run(ctx context.Context, logger *slog.Logger) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.publish(ctx, logger) }()
	defer wg.Wait()
	defer r.client.AllowRebalance()
	for ctx.Err() == nil {
		f := r.client.PollRecords(ctx, 1)
		if f.IsClientClosed() || ctx.Err() != nil {
			return
		}
		f.EachError(func(t string, p int32, e error) { logger.Error("partner fetch failed", "topic", t, "error", e) })
		f.EachRecord(func(record *kgo.Record) {
			for ctx.Err() == nil {
				e := new(partnerpb.PartnerEvent)
				err := proto.Unmarshal(record.Value, e)
				if err == nil && string(record.Key) != e.AggregateId {
					err = errors.New("partner partition key mismatch")
				}
				if err == nil {
					err = Receive(ctx, r.db, e, r.apply)
				}
				if err == nil {
					err = r.client.CommitRecords(ctx, record)
				}
				if err == nil {
					break
				}
				logger.Error("partner event failed", "event_id", e.EventId, "error", err)
				if !pause(ctx) {
					break
				}
			}
		})
		r.client.AllowRebalance()
	}
}

func (r *Relay) publish(ctx context.Context, logger *slog.Logger) {
	for ctx.Err() == nil {
		worked, err := r.PublishOne(ctx)
		if err != nil {
			attrs := []slog.Attr{slog.Any("error", err)}
			var failure *outboxError
			if errors.As(err, &failure) {
				attrs = failure.logAttrs()
			}
			logger.LogAttrs(ctx, slog.LevelError, "partner outbox failed", attrs...)
		}
		if !worked || err != nil {
			if !pause(ctx) {
				return
			}
		}
	}
}

func (r *Relay) PublishOne(ctx context.Context) (bool, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, &outboxError{operation: "partner.outbox.begin", cause: err}
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var id int64
	var eventID, topic, key string
	var payload []byte
	err = tx.QueryRow(ctx, `SELECT id,event_id,topic,aggregate_id,payload FROM partner_event_outbox WHERE published_at IS NULL ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&id, &eventID, &topic, &key, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, &outboxError{operation: "partner.outbox.read", cause: err}
	}
	failure := func(operation string, cause error) (bool, error) {
		return false, &outboxError{operation: operation, eventID: eventID, topic: topic, cause: cause}
	}
	if err = r.client.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte(key), Value: payload}).FirstErr(); err != nil {
		return failure("partner.outbox.publish", err)
	}
	if _, err = tx.Exec(ctx, `UPDATE partner_event_outbox SET published_at=now() WHERE id=$1`, id); err != nil {
		return failure("partner.outbox.mark", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return true, &outboxError{operation: "partner.outbox.commit", eventID: eventID, topic: topic, cause: err}
	}
	return true, nil
}

func pause(ctx context.Context) bool {
	t := time.NewTimer(500 * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
