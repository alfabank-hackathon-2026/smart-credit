package expire

import (
	"context"
	"fmt"
)

type UseCase struct {
	transactions TransactionManager
	queue        Queue
	assignments  Assignments
	events       Events
}

func New(tx TransactionManager, queue Queue, assignments Assignments, events Events) *UseCase {
	return &UseCase{transactions: tx, queue: queue, assignments: assignments, events: events}
}

func (uc *UseCase) RunOnce(ctx context.Context) (bool, error) {
	var expired bool
	err := uc.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		assistanceID, err := uc.queue.LockNextExpiration(ctx)
		if err != nil || assistanceID == nil {
			return err
		}

		live, err := uc.assignments.LockLive(ctx, *assistanceID)
		if err != nil {
			return err
		}

		now, err := uc.assignments.Now(ctx)
		if err != nil {
			return err
		}

		for _, assignment := range live {
			result, changed := assignment.Expire(now)
			if !changed {
				continue
			}

			occurredAt, err := uc.assignments.SaveExpired(ctx, result)
			if err != nil {
				return err
			}

			if err := uc.events.AssignmentExpired(ctx, result, occurredAt); err != nil {
				return err
			}

			expired = true
		}

		return nil
	})
	if err != nil {
		return false, fmt.Errorf("expire assignment offer: %w", err)
	}

	return expired, nil
}
