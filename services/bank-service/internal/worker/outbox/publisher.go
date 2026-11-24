package outboxworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/outbox"
)

type KafkaPublisher struct {
	client *kgo.Client
	logger *slog.Logger
}

func NewKafkaPublisher(brokers []string, logger *slog.Logger) (*KafkaPublisher, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka brokers are required for bank outbox")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return nil, fmt.Errorf("create bank events producer: %w", err)
	}
	return &KafkaPublisher{client: client, logger: logger}, nil
}

func (p *KafkaPublisher) Publish(ctx context.Context, event outboxrepository.Event) error {
	ctx = telemetry.WithTraceHeaders(ctx, event.Traceparent, event.Tracestate)
	record := &kgo.Record{Topic: event.Topic, Key: []byte(event.AggregateID), Value: event.Payload}
	err := telemetry.KafkaProducer(ctx, p.logger, record, event.ID.String(), event.Attempts, func(ctx context.Context, record *kgo.Record) error {
		return p.client.ProduceSync(ctx, record).FirstErr()
	})
	if err != nil {
		return fmt.Errorf("publish bank event: %w", err)
	}
	return nil
}

func (p *KafkaPublisher) Close() {
	if p != nil && p.client != nil {
		p.client.Close()
	}
}
