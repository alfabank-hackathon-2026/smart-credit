package expire

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

func TestExpirationUseCase(t *testing.T) {
	for _, scenario := range []string{
		"expired", "empty queue", "no live assignment", "not due", "pending", "active",
		"claim error", "lock error", "clock error", "save error", "event error", "commit error",
	} {
		t.Run(scenario, func(t *testing.T) {
			uc, assignments, events, failure := expirationFixture(t, scenario)
			worked, err := uc.RunOnce(t.Context())
			wantError := scenario == "claim error" || scenario == "lock error" || scenario == "clock error" ||
				scenario == "save error" || scenario == "event error" || scenario == "commit error"
			if wantError {
				if worked || !errors.Is(err, failure) {
					t.Fatalf("worked=%v err=%v", worked, err)
				}
				return
			}

			if err != nil || worked != (scenario == "expired") {
				t.Fatalf("worked=%v err=%v", worked, err)
			}

			if scenario != "expired" && (len(assignments.SaveExpiredCalls()) != 0 || len(events.AssignmentExpiredCalls()) != 0) {
				t.Fatal("expiration produced side effects")
			}

			if scenario == "empty queue" && len(assignments.LockLiveCalls()) != 0 {
				t.Fatal("empty queue locked an assignment")
			}
		})
	}
}

func expirationFixture(t *testing.T, scenario string) (*UseCase, *AssignmentsMock, *EventsMock, error) {
	t.Helper()
	now := time.Now().UTC()
	id, assistanceID := uuid.New(), uuid.New()
	offered := domain.Assignment{ID: id, AssistanceID: assistanceID, Status: domain.StatusOffered, Version: 1, ExpiresAt: now}
	failure := errors.New("storage unavailable")
	tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, run func(context.Context) error) error {
		if err := run(ctx); err != nil {
			return err
		}

		if scenario == "commit error" {
			return failure
		}

		return nil
	}}
	queue := &QueueMock{LockNextExpirationFunc: func(context.Context) (*uuid.UUID, error) {
		switch scenario {
		case "claim error":
			return nil, failure
		case "empty queue":
			return nil, nil
		default:
			return &assistanceID, nil
		}
	}}
	assignments := &AssignmentsMock{
		LockLiveFunc: func(_ context.Context, lockedID uuid.UUID) ([]domain.Assignment, error) {
			if lockedID != assistanceID {
				t.Fatal("wrong assistance lock")
			}

			switch scenario {
			case "lock error":
				return nil, failure
			case "no live assignment":
				return nil, nil
			case "not due":
				offered.ExpiresAt = now.Add(time.Minute)
			case "pending":
				offered.Status = domain.StatusPendingActivation
			case "active":
				offered.Status = "ACTIVE"
			}

			return []domain.Assignment{offered}, nil
		},
		NowFunc: func(context.Context) (time.Time, error) {
			if scenario == "clock error" {
				return time.Time{}, failure
			}
			return now, nil
		},
		SaveExpiredFunc: func(_ context.Context, a domain.Assignment) (time.Time, error) {
			if a.Status != domain.StatusExpired || a.Version != 2 || a.Reason != domain.ReasonOfferTimeout || a.ID != id {
				t.Fatalf("invalid expiration: %+v", a)
			}

			if scenario == "save error" {
				return time.Time{}, failure
			}
			return now, nil
		},
	}
	events := &EventsMock{AssignmentExpiredFunc: func(_ context.Context, a domain.Assignment, occurredAt time.Time) error {
		if a.ID != id || a.Version != 2 || !occurredAt.Equal(now) {
			t.Fatalf("invalid event: %+v occurred=%v", a, occurredAt)
		}

		if scenario == "event error" {
			return failure
		}
		return nil
	}}

	return New(tx, queue, assignments, events), assignments, events, failure
}
