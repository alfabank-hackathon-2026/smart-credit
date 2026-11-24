package dispatch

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
	queue       *QueueMock
	agents      *AgentsMock
	assignments *AssignmentsMock
	events      *EventsMock
	queued      model.QueuedAssistance
	slot        model.AgentSlot
}

func setup() dependencies {
	now := time.Now().UTC()
	d := dependencies{
		queued: model.QueuedAssistance{
			Request: domain.Assistance{
				ID:                 uuid.New(),
				RequestID:          uuid.New(),
				OrgID:              uuid.New(),
				Scope:              domain.Scope{NeedID: uuid.New()},
				RequestVersion:     1,
				ConsentVersion:     1,
				ClientEventVersion: 1,
				Lifecycle:          "OPEN",
				CreatedAt:          now,
			},
			Now: now,
		},
		slot: model.AgentSlot{AgentID: uuid.New(), Number: 1},
	}

	d.tx = &TransactionManagerMock{
		WithinTransactionFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
	}

	d.queue = &QueueMock{
		LockNextFunc: func(context.Context) (*model.QueuedAssistance, error) { return &d.queued, nil },
		PostponeFunc: func(context.Context, uuid.UUID, time.Duration) error { return nil },
	}

	d.agents = &AgentsMock{
		LockAvailableFunc: func(context.Context, uuid.UUID, int) (*model.AgentSlot, error) { return &d.slot, nil },
	}

	d.assignments = &AssignmentsMock{
		LockLiveFunc:    func(context.Context, uuid.UUID) ([]domain.Assignment, error) { return nil, nil },
		SaveOfferedFunc: func(context.Context, domain.Assignment, int) error { return nil },
	}

	d.events = &EventsMock{
		AssignmentOfferedFunc: func(context.Context, domain.Assignment) error { return nil },
	}

	return d
}

func (d dependencies) usecase() *UseCase {
	return New(d.tx, d.queue, d.agents, d.assignments, d.events, 5, 5*time.Minute, 5*time.Second)
}

func TestDispatchOffer(t *testing.T) {
	d := setup()
	worked, err := d.usecase().RunOnce(t.Context())
	if err != nil || !worked || len(d.events.AssignmentOfferedCalls()) != 1 {
		t.Fatalf("worked=%v err=%v", worked, err)
	}

	saved := d.assignments.SaveOfferedCalls()[0]
	emitted := d.events.AssignmentOfferedCalls()[0].Assignment
	if saved.Assignment.ID == uuid.Nil ||
		saved.Assignment.ID != emitted.ID ||
		saved.Assignment.AssistanceID != d.queued.Request.ID ||
		saved.Assignment.AgentID != d.slot.AgentID || saved.N != d.slot.Number ||
		saved.Assignment.Status != "OFFERED" ||
		!saved.Assignment.ExpiresAt.Equal(d.queued.Now.Add(5*time.Minute)) ||
		len(d.tx.WithinTransactionCalls()) != 1 {
		t.Fatalf("saved=%+v event=%+v", saved, emitted)
	}
}

func TestDispatchIdleAndPostpone(t *testing.T) {
	for _, name := range []string{"empty queue", "already assigned", "no agent"} {
		t.Run(name, func(t *testing.T) {
			d := setup()

			switch name {
			case "empty queue":
				d.queue.LockNextFunc = func(context.Context) (*model.QueuedAssistance, error) { return nil, nil }
			case "already assigned":
				d.assignments.LockLiveFunc = func(context.Context, uuid.UUID) ([]domain.Assignment, error) {
					return []domain.Assignment{{Status: "OFFERED"}}, nil
				}
			case "no agent":
				d.agents.LockAvailableFunc = func(context.Context, uuid.UUID, int) (*model.AgentSlot, error) { return nil, nil }
			}

			worked, err := d.usecase().RunOnce(t.Context())
			if err != nil || worked || len(d.events.AssignmentOfferedCalls()) != 0 ||
				len(d.assignments.SaveOfferedCalls()) != 0 {
				t.Fatalf("worked=%v err=%v", worked, err)
			}

			calls := d.queue.PostponeCalls()
			if name == "no agent" {
				if len(calls) != 1 || calls[0].UUID != d.queued.Request.ID ||
					calls[0].Duration != 5*time.Second {
					t.Fatalf("postpone calls=%+v", calls)
				}
			} else if len(calls) != 0 {
				t.Fatal("unexpected postponement")
			}
		})
	}
}

func TestDispatchErrorsAndCommitFailure(t *testing.T) {
	want := errors.New("failure")

	for _, step := range []string{"queue", "live", "agent", "save", "outbox", "postpone", "commit"} {
		t.Run(step, func(t *testing.T) {
			d := setup()

			switch step {
			case "queue":
				d.queue.LockNextFunc = func(context.Context) (*model.QueuedAssistance, error) { return nil, want }
			case "live":
				d.assignments.LockLiveFunc = func(context.Context, uuid.UUID) ([]domain.Assignment, error) { return nil, want }
			case "agent":
				d.agents.LockAvailableFunc = func(context.Context, uuid.UUID, int) (*model.AgentSlot, error) { return nil, want }
			case "save":
				d.assignments.SaveOfferedFunc = func(context.Context, domain.Assignment, int) error { return want }
			case "outbox":
				d.events.AssignmentOfferedFunc = func(context.Context, domain.Assignment) error { return want }
			case "postpone":
				d.agents.LockAvailableFunc = func(context.Context, uuid.UUID, int) (*model.AgentSlot, error) { return nil, nil }
				d.queue.PostponeFunc = func(context.Context, uuid.UUID, time.Duration) error { return want }
			case "commit":
				d.tx.WithinTransactionFunc = func(ctx context.Context, fn func(context.Context) error) error {
					if err := fn(ctx); err != nil {
						return err
					}

					return want
				}
			}

			worked, err := d.usecase().RunOnce(t.Context())
			if worked || !errors.Is(err, want) {
				t.Fatalf("worked=%v err=%v", worked, err)
			}
		})
	}
}
