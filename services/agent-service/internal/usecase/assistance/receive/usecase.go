package receive

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type UseCase struct {
	transactions TransactionManager
	processed    ProcessedEvents
	requests     Requests
	assignments  Assignments
	events       Events
}

func New(tx TransactionManager, processed ProcessedEvents, requests Requests, assignments Assignments, events Events) *UseCase {
	return &UseCase{transactions: tx, processed: processed, requests: requests, assignments: assignments, events: events}
}

func (uc *UseCase) Execute(ctx context.Context, event model.AssistanceEvent) (model.ReceiveOutcome, error) {
	if event.Metadata.ID == uuid.Nil || strings.TrimSpace(event.Metadata.CorrelationID) == "" {
		return "", domain.ErrInvalidEvent
	}

	if err := event.Snapshot.Validate(); err != nil {
		return "", err
	}
	if event.Grant != nil {
		if err := event.Grant.ValidateSnapshot(event.Snapshot); err != nil {
			return "", err
		}
	}
	var outcome model.ReceiveOutcome
	err := uc.transactions.WithinTransaction(ctx, func(txCtx context.Context) error {
		reserved, err := uc.processed.Reserve(txCtx, event)
		if err != nil {
			return err
		}

		if !reserved {
			outcome = model.OutcomeDuplicate

			return nil
		}
		current, err := uc.requests.Lock(txCtx, event.Snapshot.ID)
		if err != nil {
			return err
		}

		if current != nil {
			apply, err := event.Snapshot.CanReplace(*current)
			if err != nil {
				return err
			}

			if !apply {
				outcome = model.OutcomeSkipped

				return nil
			}
		}

		var grantAssignment *domain.Assignment
		if event.Grant != nil {
			a, err := uc.assignments.LockOwned(txCtx, event.Grant.AgentID, event.Grant.AssignmentID)
			if err != nil {
				return err
			}
			if err := a.ValidateGrantEvent(event.Snapshot, *event.Grant); err != nil {
				return err
			}
			grantAssignment = &a
		}

		if grantAssignment != nil && grantAssignment.GrantVersion != nil && event.Grant.Version < *grantAssignment.GrantVersion {
			outcome = model.OutcomeSkipped
			return nil
		}

		if err := uc.requests.Save(txCtx, event.Snapshot); err != nil {
			return err
		}

		if grantAssignment != nil && event.Grant.Status == domain.StatusActive {
			if err := uc.activateAssignment(txCtx, event, *grantAssignment); err != nil {
				return err
			}
		}

		if event.Snapshot.Lifecycle == "CLOSED" {
			if err := uc.closeAssignments(txCtx, event); err != nil {
				return err
			}
		}
		outcome = model.OutcomeApplied

		return nil
	})
	if err != nil {
		return "", fmt.Errorf("receive assistance event: %w", err)
	}

	return outcome, nil
}

func (uc *UseCase) closeAssignments(ctx context.Context, event model.AssistanceEvent) error {
	assignments, err := uc.assignments.LockLive(ctx, event.Snapshot.ID)
	if err != nil {
		return err
	}
	for _, assignment := range assignments {
		if event.Snapshot.RequestVersion > assignment.RequestVersion {
			assignment.Scope = event.Snapshot.Scope
			assignment.RequestVersion = event.Snapshot.RequestVersion
		}
		closed, err := assignment.Close(*event.Snapshot.CloseReason)
		if err != nil {
			return err
		}
		if event.Grant != nil && assignment.ID == event.Grant.AssignmentID {
			closed.GrantID, closed.GrantVersion = &event.Grant.ID, &event.Grant.Version
		}
		occurredAt, err := uc.assignments.SaveClosed(ctx, closed)
		if err != nil {
			return err
		}

		if err := uc.events.AssignmentClosed(ctx, closed, occurredAt, event.Metadata); err != nil {
			return err
		}
	}

	return nil
}

func (uc *UseCase) activateAssignment(ctx context.Context, event model.AssistanceEvent, a domain.Assignment) error {
	// A terminal assignment is never reopened. An HTTP completion or earlier event
	// has already published ACTIVE when the assignment is no longer pending.
	if a.Status == domain.StatusActive && event.Snapshot.RequestVersion > a.RequestVersion {
		updated, err := a.Rebind(event.Snapshot, *event.Grant)
		if err != nil {
			return err
		}
		at, err := uc.assignments.SaveGrantActivation(ctx, updated)
		if err != nil {
			return err
		}
		return uc.events.AssignmentActivationFinished(ctx, updated, at, event.Metadata)
	}
	if a.Status != domain.StatusPendingActivation {
		return nil
	}
	active, err := a.Activate(event.Snapshot, *event.Grant)
	if err != nil {
		return err
	}
	occurredAt, err := uc.assignments.SaveGrantActivation(ctx, active)
	if err != nil {
		return err
	}
	return uc.events.AssignmentActivationFinished(ctx, active, occurredAt, event.Metadata)
}
