package kafkapublisher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

const topic = "agent.events"

type Publisher struct{ client broker }

func New(brokers []string, timeout time.Duration) (*Publisher, error) {
	if len(brokers) == 0 || timeout <= 0 {
		return nil, errors.New("kafka brokers and positive publish timeout are required")
	}

	// Durable retries belong to outbox. One in-flight request and non-idempotent
	// writes allow failed attempts to finish without indefinite producer retries.
	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...), kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.DisableIdempotentWrite(), kgo.MaxProduceRequestsInflightPerBroker(1),
		kgo.RecordRetries(0), kgo.RecordDeliveryTimeout(timeout),
		kgo.ProduceRequestTimeout(timeout), kgo.RequestTimeoutOverhead(time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("create agent events producer: %w", err)
	}

	return &Publisher{client: client}, nil
}

func (p *Publisher) Publish(ctx context.Context, event model.OutboxEvent) error {
	if event.Topic != topic || event.ID == uuid.Nil || event.AggregateID == uuid.Nil || len(event.Payload) == 0 {
		return errors.New("invalid agent outbox event")
	}

	ctx = telemetry.WithTraceHeaders(ctx, event.Traceparent, event.Tracestate)
	record := &kgo.Record{Topic: topic, Key: []byte(event.AggregateID.String()), Value: event.Payload}
	err := telemetry.KafkaProducer(ctx, slog.Default(), record, event.ID.String(), event.Attempts,
		func(ctx context.Context, record *kgo.Record) error {
			return p.client.ProduceSync(ctx, record).FirstErr()
		})
	if err != nil {
		return fmt.Errorf("publish agent event: %w", err)
	}

	return nil
}

func (p *Publisher) Close() { p.client.Close() }
