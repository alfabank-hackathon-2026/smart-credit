// Package partnerstream transports partner events independently of the existing credit streams.
package partnerstream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

type Queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func topicFor(e *partnerpb.PartnerEvent) string {
	switch e.GetPayload().(type) {
	case *partnerpb.PartnerEvent_InvitationConfirmed:
		return "partner.origination.agent"
	case *partnerpb.PartnerEvent_CaseLinked, *partnerpb.PartnerEvent_CaseLinkFailed:
		return "partner.origination.client"
	case *partnerpb.PartnerEvent_IntakeSubmitted, *partnerpb.PartnerEvent_CollectionRouted, *partnerpb.PartnerEvent_CollectionAnswered:
		return "partner.intake.client"
	case *partnerpb.PartnerEvent_CollectionRequested:
		return "partner.intake.bank"
	case *partnerpb.PartnerEvent_CounterofferStatePublished:
		return "partner.counteroffer.bank"
	case *partnerpb.PartnerEvent_CounterofferRouted:
		return "partner.counteroffer.client"
	case *partnerpb.PartnerEvent_CounterofferDecisionAuthorized:
		return "partner.counteroffer.decisions"
	case *partnerpb.PartnerEvent_CounterofferAvailabilityChanged:
		return "partner.counteroffer.agent"
	default:
		return ""
	}
}

// Enqueue participates in the caller's domain transaction. Versions are local to one topic and aggregate.
func Enqueue(ctx context.Context, tx Queryer, topic string, event *partnerpb.PartnerEvent) error {
	if topic == "" || topic != topicFor(event) || event.GetAggregateId() == "" {
		return errors.New("invalid partner event or destination")
	}
	e := proto.Clone(event).(*partnerpb.PartnerEvent)
	if e.EventId == "" {
		e.EventId = uuid.NewString()
	}
	if e.OccurredAt == nil {
		e.OccurredAt = timestamppb.Now()
	}
	if e.CorrelationId == "" {
		e.CorrelationId = e.EventId
	}
	err := tx.QueryRow(ctx, `INSERT INTO partner_stream_versions(topic,aggregate_id,version) VALUES ($1,$2,1)
		ON CONFLICT (topic,aggregate_id) DO UPDATE SET version=partner_stream_versions.version+1 RETURNING version`,
		topic, e.AggregateId).Scan(&e.AggregateVersion)
	if err != nil {
		return fmt.Errorf("allocate partner version: %w", err)
	}
	body, err := proto.Marshal(e)
	if err != nil {
		return err
	}
	var seq int64
	return tx.QueryRow(ctx, `INSERT INTO partner_stream_outbox(event_id,topic,aggregate_id,version,payload)
		VALUES ($1,$2,$3,$4,$5) RETURNING seq`, e.EventId, topic, e.AggregateId, e.AggregateVersion, body).Scan(&seq)
}

type Worker struct {
	db     *pgxpool.Pool
	client *kgo.Client
	handle func(context.Context, *partnerpb.PartnerEvent) error
}

func New(db *pgxpool.Pool, brokers []string, group string, topics []string, handle func(context.Context, *partnerpb.PartnerEvent) error) (*Worker, error) {
	if db == nil || len(brokers) == 0 || group == "" || len(topics) == 0 || handle == nil {
		return nil, errors.New("incomplete partner transport configuration")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(topics...), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.AllowAutoTopicCreation())
	if err != nil {
		return nil, err
	}
	return &Worker{db: db, client: client, handle: handle}, nil
}

func (w *Worker) Close() { w.client.Close() }

func (w *Worker) publishNext(ctx context.Context) error {
	return pgx.BeginFunc(ctx, w.db, func(tx pgx.Tx) error {
		var seq int64
		var record kgo.Record
		var key string
		err := tx.QueryRow(ctx, `SELECT o.seq,o.topic,o.aggregate_id::text,o.payload FROM partner_stream_outbox o
			WHERE NOT EXISTS (SELECT 1 FROM partner_stream_outbox earlier WHERE earlier.topic=o.topic
			AND earlier.aggregate_id=o.aggregate_id AND earlier.version<o.version)
			ORDER BY o.seq LIMIT 1 FOR UPDATE OF o SKIP LOCKED`).Scan(&seq, &record.Topic, &key, &record.Value)
		if err != nil {
			return err
		}
		record.Key = []byte(key)
		publish, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err = w.client.ProduceSync(publish, &record).FirstErr(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM partner_stream_outbox WHERE seq=$1", seq)
		return err
	})
}

func delay(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	var publisher sync.WaitGroup
	publisher.Add(1)
	go func() {
		defer publisher.Done()
		for ctx.Err() == nil {
			err := w.publishNext(ctx)
			if errors.Is(err, pgx.ErrNoRows) {
				delay(ctx, 300*time.Millisecond)
			} else if err != nil && ctx.Err() == nil {
				logger.Warn("partner outbox delivery pending", "operation", "partner.stream.publish", "error", err)
				delay(ctx, time.Second)
			}
		}
	}()
	defer publisher.Wait()
	for ctx.Err() == nil {
		fetch := w.client.PollRecords(ctx, 1)
		if err := fetch.Err(); err != nil {
			w.client.AllowRebalance()
			if ctx.Err() == nil {
				delay(ctx, time.Second)
			}
			continue
		}
		for _, record := range fetch.Records() {
			w.processRecord(ctx, logger, record)
		}
		w.client.AllowRebalance()
	}
}

func (w *Worker) processRecord(ctx context.Context, logger *slog.Logger, record *kgo.Record) {
	var e partnerpb.PartnerEvent
	valid := proto.Unmarshal(record.Value, &e) == nil && topicFor(&e) == record.Topic && e.AggregateId == string(record.Key) && e.EventId != "" && e.AggregateVersion > 0
	var nextWarning time.Time
	var lastOperation string
	for attempt := 1; ctx.Err() == nil; attempt++ {
		operation := "partner.stream.validate"
		err := errors.New("invalid partner envelope")
		if valid {
			operation = "partner.stream.apply"
			err = w.handle(ctx, &e)
			if err == nil {
				operation = "partner.stream.commit"
				err = w.client.CommitRecords(ctx, record)
			}
		}
		if err == nil || ctx.Err() != nil {
			return
		}
		if now := time.Now(); operation != lastOperation || !now.Before(nextWarning) {
			log := logger
			if errors.Is(err, pgx.ErrNoRows) {
				log = log.With("code", "ROW_NOT_FOUND")
			}
			log.WarnContext(ctx, "partner event pending", "operation", operation, "event_id", e.EventId, "topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "attempt", attempt, "error", err)
			lastOperation = operation
			nextWarning = now.Add(time.Minute)
		}
		delay(ctx, time.Second)
	}
}
