package clientevents

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type loanReceiverFunc func(context.Context, servicing.Command) (bool, error)

func (f loanReceiverFunc) Receive(ctx context.Context, c servicing.Command) (bool, error) {
	return f(ctx, c)
}

func TestLoanEnvelopeValidationPrecedesBusinessChanges(t *testing.T) {
	id := uuid.NewString()
	makeEvent := func() *eventspb.Event {
		return &eventspb.Event{EventId: uuid.NewString(), AggregateType: "Loan", AggregateId: id, AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: "correlation", Payload: &eventspb.Event_TrancheRequested{TrancheRequested: &eventspb.TrancheRequested{LoanId: id, OrgId: uuid.NewString(), RequestId: uuid.NewString(), Amount: &commonpb.Money{AmountKopecks: 100, Currency: "RUB"}, ExpectedLoanVersion: 1}}}
	}
	calls := 0
	r := &Router{Loans: loanReceiverFunc(func(context.Context, servicing.Command) (bool, error) { calls++; return true, nil })}
	for _, change := range []func(*eventspb.Event){
		func(e *eventspb.Event) { e.AggregateType = "APPLICATION" },
		func(e *eventspb.Event) { e.GetTrancheRequested().LoanId = uuid.NewString() },
		func(e *eventspb.Event) { e.GetTrancheRequested().OrgId = "invalid" },
		func(e *eventspb.Event) { e.GetTrancheRequested().RequestId = "invalid" },
		func(e *eventspb.Event) { e.GetTrancheRequested().Amount.AmountKopecks = 0 },
		func(e *eventspb.Event) { e.GetTrancheRequested().ExpectedLoanVersion = 0 },
		func(e *eventspb.Event) { e.GetTrancheRequested().Amount.Currency = "USD" },
	} {
		event := makeEvent()
		change(event)
		if applied, err := r.Execute(context.Background(), event); err == nil || applied {
			t.Fatal("invalid command accepted")
		}
	}
	if calls != 0 {
		t.Fatal("invalid command reached usecase")
	}
	if applied, err := r.Execute(context.Background(), makeEvent()); err != nil || !applied || calls != 1 {
		t.Fatal(calls, err)
	}
}
