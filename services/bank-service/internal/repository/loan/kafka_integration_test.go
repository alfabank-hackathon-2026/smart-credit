package loanrepository_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	consumer "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/consumer/clientevents"
	outbox "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/outbox"
	relay "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/outbox"
)

func TestKafkaCommandsRestartDuplicateAndPublicSnapshots(t *testing.T) {
	brokers := os.Getenv("BANK_TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("BANK_TEST_KAFKA_BROKERS is not set")
	}
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	producer, e := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...))
	if e != nil {
		t.Fatal(e)
	}
	defer producer.Close()
	reader, e := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...), kgo.ConsumeTopics("bank.events"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	group := "bank-servicing-check-" + uuid.NewString()
	start := func() func() {
		c, err := consumer.New(strings.Split(brokers, ","), group, &fixtureReceiver{loanID: f.loan, router: &consumer.Router{Loans: f.u}})
		if err != nil {
			t.Fatal(err)
		}
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); c.Run(runCtx, logger) }()
		return func() { stop(); c.Close(); <-done }
	}
	stop := start()
	id := uuid.New()
	event := &eventspb.Event{EventId: uuid.NewString(), AggregateType: "Loan", AggregateId: f.loan.String(), AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(), Payload: &eventspb.Event_TrancheRequested{TrancheRequested: &eventspb.TrancheRequested{LoanId: f.loan.String(), OrgId: f.org.String(), RequestId: id.String(), Amount: &commonpb.Money{AmountKopecks: 30000000, Currency: "RUB"}, ExpectedLoanVersion: 1}}}
	send := func(event *eventspb.Event) {
		t.Helper()
		b, err := proto.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		record := &kgo.Record{Topic: "client.events", Key: []byte(event.AggregateId), Value: b, Headers: []kgo.RecordHeader{{Key: "traceparent", Value: []byte("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")}}}
		if err = producer.ProduceSync(ctx, record).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	waitVersion := func(v int64) {
		t.Helper()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			if f.state(t).Loan.Version >= v {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("consumer failed to advance", ctx.Err())
			case <-ticker.C:
			}
		}
	}
	send(event)
	send(event)
	waitVersion(2)
	stop()
	if len(f.state(t).Tranches) != 1 {
		t.Fatal("duplicate command")
	}
	f.decide(t, id, "TRANCHE")
	stop = start()
	defer stop()
	send(event)
	payment := uuid.New()
	s := f.state(t)
	repayment := &eventspb.Event{EventId: uuid.NewString(), AggregateType: "Loan", AggregateId: f.loan.String(), AggregateVersion: 2, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(), Payload: &eventspb.Event_RepaymentRequested{RepaymentRequested: &eventspb.RepaymentRequested{LoanId: f.loan.String(), OrgId: f.org.String(), RequestId: payment.String(), Amount: &commonpb.Money{AmountKopecks: 10000000, Currency: "RUB"}, Kind: commonpb.RepaymentKind_REPAYMENT_KIND_EARLY_PARTIAL, ExpectedLoanVersion: s.Loan.Version}}}
	send(repayment)
	waitVersion(4)
	f.decide(t, payment, "REPAYMENT")
	publisher, e := relay.NewKafkaPublisher(strings.Split(brokers, ","), logger)
	if e != nil {
		t.Fatal(e)
	}
	defer publisher.Close()
	store := outbox.NewLoan(f.db)
	worker := relay.New(store, publisher)
	for {
		processed, err := worker.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !processed {
			break
		}
	}
	target := f.state(t).Loan.Version
	last := int64(0)
	for last < target && ctx.Err() == nil {
		records := reader.PollRecords(ctx, 20)
		if records.Err() != nil {
			t.Fatal(records.Err())
		}
		records.EachRecord(func(record *kgo.Record) {
			var event eventspb.Event
			if err := proto.Unmarshal(record.Value, &event); err != nil {
				t.Error(err)
				return
			}
			if event.AggregateId != f.loan.String() {
				return
			}
			if event.AggregateVersion <= last {
				t.Errorf("version order %d after %d", event.AggregateVersion, last)
			}
			last = event.AggregateVersion
			state := event.GetLoanPublicStatePublished()
			if !validSnapshot(&event, f.org) {
				t.Error("invalid snapshot")
			}
			if last == target && (state.Loan.PrincipalOutstanding.AmountKopecks != 20000000 || state.Loan.AvailableLimit.AmountKopecks != 70000000 || len(state.Transactions) != 2) {
				t.Errorf("wrong snapshot %v", state)
			}
		})
	}
	if last != target {
		t.Fatal("snapshot delivery timed out", last, target)
	}
}

// Each run owns a fresh PostgreSQL schema; records of previous fixtures stay in the test broker.
// Production consumers still reject foreign or unknown loan commands without committing them.
type fixtureReceiver struct {
	loanID uuid.UUID
	router *consumer.Router
}

func (r *fixtureReceiver) Execute(ctx context.Context, e *eventspb.Event) (bool, error) {
	if e.GetAggregateId() != r.loanID.String() {
		return false, nil
	}
	return r.router.Execute(ctx, e)
}

func validSnapshot(e *eventspb.Event, org uuid.UUID) bool {
	s := e.GetLoanPublicStatePublished()
	return s != nil && e.AggregateType == "Loan" && s.GetLoan().GetVersion() == e.AggregateVersion && s.OrgId == org.String()
}
