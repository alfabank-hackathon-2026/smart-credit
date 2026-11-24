package receive

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type dependencies struct {
	tx          *TransactionManagerMock
	processed   *ProcessedEventsMock
	requests    *RequestsMock
	assignments *AssignmentsMock
	events      *EventsMock
}

func testDependencies() dependencies {
	return dependencies{
		tx:        &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }},
		processed: &ProcessedEventsMock{ReserveFunc: func(context.Context, model.AssistanceEvent) (bool, error) { return true, nil }},
		requests: &RequestsMock{
			LockFunc: func(context.Context, uuid.UUID) (*domain.Assistance, error) { return nil, nil },
			SaveFunc: func(context.Context, domain.Assistance) error { return nil },
		},
		assignments: &AssignmentsMock{
			LockLiveFunc:   func(context.Context, uuid.UUID) ([]domain.Assignment, error) { return nil, nil },
			SaveClosedFunc: func(context.Context, domain.Assignment) (time.Time, error) { return time.Now(), nil },
		},
		events: &EventsMock{AssignmentClosedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return nil }},
	}
}

func (d dependencies) usecase() *UseCase {
	return New(d.tx, d.processed, d.requests, d.assignments, d.events)
}

func input() model.AssistanceEvent {
	return model.AssistanceEvent{
		Metadata: model.EventMetadata{ID: uuid.New(), CorrelationID: "correlation"},
		Snapshot: domain.Assistance{
			ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(), Scope: domain.Scope{NeedID: uuid.New()},
			RequestVersion: 1, ConsentVersion: 1, ClientEventVersion: 1, Lifecycle: "OPEN", CreatedAt: time.Now().UTC(),
		},
	}
}

func TestReceiveOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fresh   bool
		stale   bool
		outcome model.ReceiveOutcome
		saves   int
	}{
		{"new request", true, false, model.OutcomeApplied, 1},
		{"duplicate event", false, false, model.OutcomeDuplicate, 0},
		{"stale event", true, true, model.OutcomeSkipped, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := input()
			d := testDependencies()
			d.processed.ReserveFunc = func(context.Context, model.AssistanceEvent) (bool, error) { return tc.fresh, nil }

			if tc.stale {
				previous := event.Snapshot
				previous.ClientEventVersion++
				d.requests.LockFunc = func(context.Context, uuid.UUID) (*domain.Assistance, error) { return &previous, nil }
			}

			outcome, err := d.usecase().Execute(t.Context(), event)
			saves, transactions := len(d.requests.SaveCalls()), len(d.tx.WithinTransactionCalls())

			if err != nil || outcome != tc.outcome || saves != tc.saves || transactions != 1 {
				t.Fatalf("outcome=%s saves=%d transactions=%d err=%v", outcome, saves, transactions, err)
			}
		})
	}
}

func TestReceiveDoesNotReportSuccessBeforeCommit(t *testing.T) {
	want := errors.New("commit failed")
	d := testDependencies()
	d.tx.WithinTransactionFunc = func(ctx context.Context, fn func(context.Context) error) error {
		if err := fn(ctx); err != nil {
			return err
		}

		return want
	}

	outcome, err := d.usecase().Execute(t.Context(), input())

	if outcome != "" || !errors.Is(err, want) {
		t.Fatalf("outcome=%s err=%v", outcome, err)
	}
}

func TestCancellationFailurePropagatesForRollback(t *testing.T) {
	event := input()
	closedAt, reason := event.Snapshot.CreatedAt.Add(time.Minute), "CLIENT_CANCELLED"
	event.Snapshot.Lifecycle, event.Snapshot.ClosedAt, event.Snapshot.CloseReason = "CLOSED", &closedAt, &reason

	d := testDependencies()
	d.assignments.LockLiveFunc = func(context.Context, uuid.UUID) ([]domain.Assignment, error) {
		return []domain.Assignment{{ID: uuid.New(), Version: 4, Status: "PENDING_ACTIVATION"}}, nil
	}

	var saved domain.Assignment
	d.assignments.SaveClosedFunc = func(_ context.Context, assignment domain.Assignment) (time.Time, error) {
		saved = assignment

		return time.Now(), nil
	}

	want := errors.New("outbox unavailable")
	d.events.AssignmentClosedFunc = func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return want }

	outcome, err := d.usecase().Execute(t.Context(), event)

	if outcome != "" || !errors.Is(err, want) || len(d.events.AssignmentClosedCalls()) != 1 || len(d.assignments.SaveClosedCalls()) != 1 || saved.Version != 5 || saved.Status != "CLOSED" {
		t.Fatalf("outcome=%s assignment=%+v err=%v", outcome, saved, err)
	}
}

func TestInvalidInputNeverStartsTransaction(t *testing.T) {
	event := input()
	event.Snapshot.Scope.NeedID = uuid.Nil
	d := testDependencies()

	_, err := d.usecase().Execute(t.Context(), event)

	if !errors.Is(err, domain.ErrInvalidEvent) || len(d.tx.WithinTransactionCalls()) != 0 {
		t.Fatalf("transactions=%d err=%v", len(d.tx.WithinTransactionCalls()), err)
	}
}
