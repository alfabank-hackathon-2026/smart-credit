package clientassistance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestCommitOnlyAfterSuccessfulReceive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	broker := &BrokerMock{CommitRecordsFunc: func(context.Context, ...*kgo.Record) error { cancel(); return nil }}
	calls := 0
	receiver := &ReceiverMock{ExecuteFunc: func(context.Context, model.AssistanceEvent) (model.ReceiveOutcome, error) {
		calls++

		if len(broker.CommitRecordsCalls()) != 0 {
			t.Fatal("offset committed before receive completed")
		}

		if calls == 1 {
			return "", errors.New("database commit failed")
		}

		return model.OutcomeApplied, nil
	}}

	consumer := &Consumer{client: broker, receiver: receiver, retryDelay: time.Millisecond}
	consumer.process(ctx, record(t, fixture()), slog.New(slog.NewTextHandler(io.Discard, nil)))

	if calls != 2 || len(broker.CommitRecordsCalls()) != 1 || consumer.blocked.Load() {
		t.Fatalf("receive calls=%d commits=%d blocked=%v", calls, len(broker.CommitRecordsCalls()), consumer.blocked.Load())
	}
}

func TestOffsetCommitFailureRetriesAlreadyAppliedEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	commits := 0
	broker := &BrokerMock{CommitRecordsFunc: func(context.Context, ...*kgo.Record) error {
		commits++

		if commits == 1 {
			return errors.New("Kafka unavailable")
		}

		cancel()

		return nil
	}}

	calls := 0
	receiver := &ReceiverMock{ExecuteFunc: func(context.Context, model.AssistanceEvent) (model.ReceiveOutcome, error) {
		calls++

		if calls == 1 {
			return model.OutcomeApplied, nil
		}

		return model.OutcomeDuplicate, nil
	}}

	consumer := &Consumer{client: broker, receiver: receiver, retryDelay: time.Millisecond}
	consumer.process(ctx, record(t, fixture()), slog.New(slog.NewTextHandler(io.Discard, nil)))

	if calls != 2 || len(broker.CommitRecordsCalls()) != 2 || consumer.blocked.Load() {
		t.Fatalf("receive calls=%d commits=%d blocked=%v", calls, len(broker.CommitRecordsCalls()), consumer.blocked.Load())
	}
}

func TestUnsupportedEventIsNotAcknowledgedAndFailsReadiness(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	event := fixture()
	event.SchemaVersion = 2
	broker, receiver := &BrokerMock{}, &ReceiverMock{}
	consumer := &Consumer{client: broker, receiver: receiver, retryDelay: time.Millisecond}
	consumer.process(ctx, record(t, event), slog.New(slog.NewTextHandler(io.Discard, nil)))

	if len(broker.CommitRecordsCalls()) != 0 || len(receiver.ExecuteCalls()) != 0 || consumer.Ready(t.Context()) == nil {
		t.Fatalf("commits=%d blocked=%v", len(broker.CommitRecordsCalls()), consumer.blocked.Load())
	}
}

func TestRunProcessesFetchedRecordDespiteAnotherPartitionError(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	r := record(t, fixture())
	broker := &BrokerMock{
		PollRecordsFunc: func(context.Context, int) kgo.Fetches {
			return kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: topic, Partitions: []kgo.FetchPartition{
				{Partition: 0, Records: []*kgo.Record{r}},
				{Partition: 1, Err: errors.New("partition temporarily unavailable")},
			}}}}}
		},
		CommitRecordsFunc:  func(context.Context, ...*kgo.Record) error { cancel(); return nil },
		AllowRebalanceFunc: func() {},
	}
	receiver := &ReceiverMock{ExecuteFunc: func(context.Context, model.AssistanceEvent) (model.ReceiveOutcome, error) {
		return model.OutcomeApplied, nil
	}}
	consumer := &Consumer{client: broker, receiver: receiver, retryDelay: time.Millisecond}
	consumer.Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if len(receiver.ExecuteCalls()) != 1 || len(broker.CommitRecordsCalls()) != 1 || len(broker.AllowRebalanceCalls()) != 2 {
		t.Fatalf("receive calls=%d commits=%d rebalances=%d", len(receiver.ExecuteCalls()), len(broker.CommitRecordsCalls()), len(broker.AllowRebalanceCalls()))
	}
}

func TestCancellationAfterPollReleasesRebalanceGate(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	broker := &BrokerMock{
		PollRecordsFunc: func(context.Context, int) kgo.Fetches {
			cancel()
			return nil
		},
		AllowRebalanceFunc: func() {},
	}
	consumer := &Consumer{client: broker}
	consumer.Run(ctx, nil)
	if len(broker.AllowRebalanceCalls()) != 1 {
		t.Fatal("cancelled final poll left rebalance gate locked")
	}
}
