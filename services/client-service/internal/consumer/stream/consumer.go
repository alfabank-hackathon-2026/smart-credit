package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

const retryDelay = 2 * time.Second

type Consumer struct {
	client *kgo.Client
	apply  func(context.Context, *kgo.Record) (string, string, error)
}

func New(brokers []string, group, topic string, apply func(context.Context, *kgo.Record) (string, string, error)) (*Consumer, error) {
	if len(brokers) == 0 || group == "" || apply == nil {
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
		return nil, fmt.Errorf("create Kafka events consumer: %w", err)
	}
	return &Consumer{client: client, apply: apply}, nil
}

func (c *Consumer) Close() {
	if c != nil && c.client != nil {
		c.client.CloseAllowingRebalance()
	}
}

func (c *Consumer) Run(ctx context.Context, logger *slog.Logger) {
	for ctx.Err() == nil {
		fetches := c.client.PollRecords(ctx, 1)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return
		}
		fetchError := false
		fetches.EachError(func(recordTopic string, partition int32, err error) {
			fetchError = true
			logger.Error("Kafka events fetch failed", "topic", recordTopic, "partition", partition, "error", err)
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
			logger.ErrorContext(attemptCtx, "Kafka event processing failed", "topic", record.Topic,
				"partition", record.Partition, "offset", record.Offset,
				"event_id", eventID, "aggregate_id", aggregateID, "error", err)
			if !pause(ctx) {
				return
			}
		}
		c.client.AllowRebalance()
	}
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
