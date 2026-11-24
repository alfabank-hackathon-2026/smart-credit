package bankevents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

const (
	topic      = "bank.events"
	retryDelay = 2 * time.Second
)

type Receiver interface {
	Execute(context.Context, *eventspb.Event) (bool, error)
}

type Consumer struct {
	client   *kgo.Client
	receiver Receiver
}

func New(brokers []string, group string, receiver Receiver) (*Consumer, error) {
	if len(brokers) == 0 || group == "" || receiver == nil {
		return nil, errors.New("kafka brokers, consumer group and receiver are required")
	}
	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		return nil, fmt.Errorf("create bank events consumer: %w", err)
	}
	return &Consumer{client: client, receiver: receiver}, nil
}

func (c *Consumer) Close() {
	if c != nil && c.client != nil {
		c.client.Close()
	}
}

func (c *Consumer) Run(ctx context.Context, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	for ctx.Err() == nil {
		fetches := c.client.PollRecords(ctx, 1)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return
		}
		fetchError := false
		fetches.EachError(func(recordTopic string, partition int32, err error) {
			fetchError = true
			logger.Error("bank events fetch failed", "topic", recordTopic, "partition", partition, "error", err)
		})
		if fetchError && !pause(ctx) {
			return
		}
		var record *kgo.Record
		var highWatermark int64
		fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
			if len(partition.Records) != 0 {
				record = partition.Records[0]
				highWatermark = partition.HighWatermark
			}
		})
		if record == nil {
			continue
		}
		for ctx.Err() == nil {
			attemptCtx, finish := telemetry.KafkaConsumer(ctx, record)
			eventID, aggregateID, err := c.apply(attemptCtx, record)
			if err == nil {
				err = c.client.CommitRecords(attemptCtx, record)
			}
			finish(err)
			if err == nil {
				telemetry.ObserveKafkaLag(attemptCtx, record.Topic, record.Partition, highWatermark-record.Offset-1)
				logger.InfoContext(attemptCtx, "Kafka event processed", "operation", "kafka.process", "outcome", "success",
					"topic", record.Topic, "event_id", eventID, "aggregate_id", aggregateID)
				break
			}
			logger.ErrorContext(attemptCtx, "bank event processing failed", "topic", record.Topic,
				"partition", record.Partition, "offset", record.Offset,
				"event_id", eventID, "aggregate_id", aggregateID, "error", err)
			if !pause(ctx) {
				return
			}
		}
	}
}

func (c *Consumer) apply(ctx context.Context, record *kgo.Record) (string, string, error) {
	if record.Topic != topic {
		return "", "", fmt.Errorf("unexpected Kafka topic %q", record.Topic)
	}
	event := new(eventspb.Event)
	if err := proto.Unmarshal(record.Value, event); err != nil {
		return "", "", fmt.Errorf("decode protobuf event: %w", err)
	}
	if string(record.Key) != event.GetAggregateId() {
		return event.GetEventId(), event.GetAggregateId(), errors.New("kafka key differs from aggregate_id")
	}
	applied, err := c.receiver.Execute(ctx, event)
	if state := event.GetApplicationPublicStatePublished(); err == nil && applied && state != nil {
		telemetry.ObserveCreditTransition(ctx, state.GetStatus().String())
	}
	return event.GetEventId(), event.GetAggregateId(), err
}

func pause(ctx context.Context) bool {
	timer := time.NewTimer(retryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
