package clientevents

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
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

const (
	retryDelay = 2 * time.Second
	topic      = "client.events"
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
		kgo.BlockRebalanceOnPoll(),
	)
	if err != nil {
		return nil, fmt.Errorf("create client events consumer: %w", err)
	}
	return &Consumer{client: client, receiver: receiver}, nil
}

func (c *Consumer) Close() {
	if c != nil && c.client != nil {
		c.client.CloseAllowingRebalance()
	}
}

func (c *Consumer) Run(ctx context.Context, logger *slog.Logger) {
	defer c.client.AllowRebalance()
	for ctx.Err() == nil {
		fetches := c.client.PollRecords(ctx, 1)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return
		}
		fetchError := false
		fetches.EachError(func(topic string, partition int32, err error) {
			fetchError = true
			logger.Error("client events fetch failed", "topic", topic, "partition", partition, "error", err)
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
			c.client.AllowRebalance()
			continue
		}
		for ctx.Err() == nil {
			attemptCtx, finish := telemetry.KafkaConsumer(ctx, record)
			eventID, applicationID, err := c.apply(attemptCtx, record)
			if errors.Is(err, receive.ErrEventSkipped) {
				logger.WarnContext(attemptCtx, "client event skipped: it no longer matches the case state",
					"partition", record.Partition, "offset", record.Offset,
					"event_id", eventID, "application_id", applicationID, "error", err)
				err = nil
			}
			if err == nil {
				err = c.client.CommitRecords(attemptCtx, record)
			}
			finish(err)
			if err == nil {
				telemetry.ObserveKafkaLag(attemptCtx, record.Topic, record.Partition, highWatermark-record.Offset-1)
				logger.InfoContext(attemptCtx, "Kafka event processed", "operation", "kafka.process", "outcome", "success",
					"topic", record.Topic, "event_id", eventID, "application_id", applicationID)
				break
			}
			logger.ErrorContext(attemptCtx, "client event processing failed", "topic", record.Topic,
				"partition", record.Partition, "offset", record.Offset,
				"event_id", eventID, "application_id", applicationID, "error", err)
			if !pause(ctx) {
				return
			}
		}
		c.client.AllowRebalance()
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
	_, err := c.receiver.Execute(ctx, event)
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
