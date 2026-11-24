package dispatch

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

type UseCase struct {
	transactions TransactionManager
	queue        Queue
	agents       Agents
	assignments  Assignments
	events       Events
	capacity     int
	offerTTL     time.Duration
	retryDelay   time.Duration
}

func New(
	tx TransactionManager,
	queue Queue,
	agents Agents,
	assignments Assignments,
	events Events,
	capacity int,
	offerTTL, retryDelay time.Duration,
) *UseCase {
	return &UseCase{
		transactions: tx,
		queue:        queue,
		agents:       agents,
		assignments:  assignments,
		events:       events,
		capacity:     capacity,
		offerTTL:     offerTTL,
		retryDelay:   retryDelay,
	}
}

func (uc *UseCase) RunOnce(ctx context.Context) (bool, error) {
	var offered bool
	err := uc.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		queued, err := uc.queue.LockNext(ctx)
		if err != nil || queued == nil {
			return err
		}

		live, err := uc.assignments.LockLive(ctx, queued.Request.ID)
		if err != nil || len(live) != 0 {
			return err
		}

		slot, err := uc.agents.LockAvailable(ctx, queued.Request.ID, uc.capacity)
		if err != nil {
			return err
		}

		if slot == nil {
			return uc.queue.Postpone(ctx, queued.Request.ID, uc.retryDelay)
		}

		assignment, err := domain.OfferAssignment(
			uuid.New(),
			queued.Request,
			slot.AgentID,
			queued.Now,
			uc.offerTTL,
		)
		if err != nil {
			return err
		}

		if err := uc.assignments.SaveOffered(ctx, assignment, slot.Number); err != nil {
			return err
		}

		if err := uc.events.AssignmentOffered(ctx, assignment); err != nil {
			return err
		}

		offered = true

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("dispatch assistance request: %w", err)
	}

	return offered, nil
}
