package respond

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type UseCase struct {
	transactions TransactionManager
	requests     Requests
	assignments  Assignments
	idempotency  Idempotency
	events       Events
}

func New(
	tx TransactionManager,
	requests Requests,
	assignments Assignments,
	idempotency Idempotency,
	events Events,
) *UseCase {
	return &UseCase{
		transactions: tx,
		requests:     requests,
		assignments:  assignments,
		idempotency:  idempotency,
		events:       events,
	}
}

func (uc *UseCase) Execute(ctx context.Context, cmd model.AssignmentCommand) (domain.Assignment, error) {
	if cmd.AgentID == uuid.Nil || cmd.AssignmentID == uuid.Nil || cmd.Key == uuid.Nil || cmd.Version < 1 ||
		(cmd.Action != domain.ActionAccept && cmd.Action != domain.ActionDecline) {
		return domain.Assignment{}, domain.ErrInvalidAssignmentCommand
	}

	var result domain.Assignment
	err := uc.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		// Resolve ownership without locking the assignment before its assistance.
		current, err := uc.assignments.Get(ctx, cmd.AgentID, cmd.AssignmentID)
		if err != nil {
			return err
		}

		if current.AgentID != cmd.AgentID {
			return domain.ErrAssignmentNotFound
		}

		saved, err := uc.idempotency.Reserve(ctx, cmd)
		if err != nil {
			return err
		}

		if saved != nil {
			result = *saved
			return nil
		}

		request, err := uc.requests.Lock(ctx, current.AssistanceID)
		if err != nil {
			return err
		}

		if request == nil {
			return domain.ErrAssignmentNotFound
		}

		current, err = uc.assignments.LockOwned(ctx, cmd.AgentID, cmd.AssignmentID)
		if err != nil {
			return err
		}

		now, err := uc.assignments.Now(ctx)
		if err != nil {
			return err
		}

		result, err = current.Respond(*request, cmd.Version, cmd.Action, now)
		if err != nil {
			return err
		}

		occurredAt, err := uc.assignments.SaveResponse(ctx, result, cmd.Metadata)
		if err != nil {
			return err
		}

		if err := uc.events.AssignmentResponded(ctx, result, occurredAt, cmd.Metadata); err != nil {
			return err
		}

		return uc.idempotency.Complete(ctx, cmd, result)
	})
	if err != nil {
		if commandError(err) {
			return domain.Assignment{}, err
		}

		return domain.Assignment{}, fmt.Errorf("%w: %w", domain.ErrAssignmentCommandUnavailable, err)
	}

	return result, nil
}

func commandError(err error) bool {
	for _, known := range []error{
		domain.ErrAssignmentNotFound, domain.ErrInvalidAssignmentCommand,
		domain.ErrAssignmentVersionConflict, domain.ErrAssignmentStateConflict,
		domain.ErrOfferExpired, domain.ErrRequestClosed, domain.ErrScopeChanged, domain.ErrIdempotencyConflict,
	} {
		if errors.Is(err, known) {
			return true
		}
	}

	return false
}
