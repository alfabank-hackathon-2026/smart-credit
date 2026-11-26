package clientassistance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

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

func TestTelemetryLinksReceiveAndCommitToKafkaParent(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(old); _ = provider.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	const parent = "00-11111111111111111111111111111111-2222222222222222-01"
	rec := record(t, fixture())
	rec.Headers = append(rec.Headers, kgo.RecordHeader{Key: "traceparent", Value: []byte(parent)})
	var received trace.SpanContext
	receiver := &ReceiverMock{ExecuteFunc: func(ctx context.Context, _ model.AssistanceEvent) (model.ReceiveOutcome, error) {
		received = trace.SpanContextFromContext(ctx)
		return model.OutcomeApplied, nil
	}}
	broker := &BrokerMock{CommitRecordsFunc: func(ctx context.Context, _ ...*kgo.Record) error {
		if !trace.SpanContextFromContext(ctx).Equal(received) {
			t.Error("commit lost receive span")
		}
		cancel()
		return nil
	}}
	consumer := &Consumer{client: broker, receiver: receiver, retryDelay: time.Millisecond}
	consumer.process(ctx, rec, slog.New(slog.NewTextHandler(io.Discard, nil)))
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("consumer spans=%d", len(spans))
	}
	if !received.IsValid() || received.TraceID().String() != "11111111111111111111111111111111" {
		t.Fatalf("parent lost: %v", received)
	}
	if spans[0].Parent().SpanID().String() != "2222222222222222" {
		t.Fatal("incorrect Kafka parent")
	}
}
