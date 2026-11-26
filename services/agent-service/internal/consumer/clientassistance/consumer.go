package clientassistance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

const topic = "client.assistance.events"

type Consumer struct {
	client      broker
	receiver    Receiver
	retryDelay  time.Duration
	blocked     atomic.Bool
	fetchFailed atomic.Bool
}

func New(brokers []string, group string, receiver Receiver) (*Consumer, error) {
	if len(brokers) == 0 || group == "" || receiver == nil {
		return nil, errors.New("kafka brokers, consumer group and receiver are required")
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	if err != nil {
		return nil, fmt.Errorf("create assistance consumer: %w", err)
	}

	return &Consumer{client: client, receiver: receiver, retryDelay: 2 * time.Second}, nil
}

func (c *Consumer) Close() {
	c.client.CloseAllowingRebalance()
}

func (c *Consumer) Ready(ctx context.Context) error {
	if c.blocked.Load() || c.fetchFailed.Load() {
		return errors.New("assistance event processing is blocked")
	}

	return c.client.Ping(ctx)
}

func (c *Consumer) Run(ctx context.Context, logger *slog.Logger) {
	// A final poll can acquire the rebalance gate after Close starts. Release it
	// on every exit, including context cancellation immediately after polling.
	defer c.client.AllowRebalance()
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
			logger.Error("assistance events fetch failed", "topic", recordTopic, "partition", partition, "error", err)
		})
		c.fetchFailed.Store(fetchError)
		var record *kgo.Record
		fetches.EachRecord(func(value *kgo.Record) { record = value })

		if record == nil {
			c.client.AllowRebalance()

			if fetchError && !pause(ctx, c.retryDelay) {
				return
			}
			continue
		}
		c.process(ctx, record, logger)
		c.client.AllowRebalance()
	}
}

func (c *Consumer) process(ctx context.Context, record *kgo.Record, logger *slog.Logger) {
	for ctx.Err() == nil {
		started := time.Now()
		attemptCtx, finish := telemetry.KafkaConsumer(ctx, record)
		event, err := convert(record)
		var outcome string

		if err == nil {
			result, receiveErr := c.receiver.Execute(attemptCtx, event)
			err = receiveErr
			outcome = string(result)
		}

		if err == nil {
			err = c.client.CommitRecords(attemptCtx, record)
		}

		finish(err)

		if err == nil {
			c.blocked.Store(false)
			logger.InfoContext(attemptCtx, "assistance event processed", "outcome", outcome, "event_id", event.Metadata.ID,
				"assistance_id", event.Snapshot.ID, "correlation_id", event.Metadata.CorrelationID,
				"traceparent", event.Metadata.Traceparent, "duration", time.Since(started))
			return
		}
		c.blocked.Store(true)
		logger.ErrorContext(attemptCtx, "assistance event processing failed", "topic", record.Topic, "partition", record.Partition,
			"offset", record.Offset, "event_id", event.Metadata.ID, "assistance_id", event.Snapshot.ID, "error", err)

		if !pause(ctx, c.retryDelay) {
			return
		}
	}
}

func pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
