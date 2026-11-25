package activate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type UseCase struct {
	transactions TransactionManager
	jobs         Jobs
	requests     Requests
	assignments  Assignments
	client       Client
	events       Events
	lease        time.Duration
	retry        time.Duration
}

func New(tx TransactionManager, jobs Jobs, requests Requests, assignments Assignments,
	client Client, events Events, lease, retry time.Duration,
) *UseCase {
	return &UseCase{
		transactions: tx, jobs: jobs, requests: requests, assignments: assignments,
		client: client, events: events, lease: lease, retry: retry,
	}
}

func (uc *UseCase) RunOnce(ctx context.Context) (bool, error) {
	job, found, err := uc.jobs.ClaimNext(ctx, uc.lease)
	if err != nil || !found {
		return false, err
	}
	a, err := uc.assignments.Get(ctx, job.Assignment.AgentID, job.Assignment.ID)
	if err != nil {
		return true, err
	}
	if a.Status != domain.StatusPendingActivation {
		return true, nil
	}
	job.Assignment = a
	// The claim is committed before the remote call. Never hold aggregate locks over HTTP.
	grant, activationErr := uc.client.Activate(ctx, job)
	var refusal *model.ActivationRefusal
	switch {
	case activationErr == nil:
		activationErr = grant.Validate(a)
	case errors.As(activationErr, &refusal):
		if refusal.Reason == "" {
			return true, errors.Join(fmt.Errorf("%w: %s", domain.ErrActivationUnresolved, refusal.Code), uc.jobs.Block(ctx, job, refusal.Code))
		}
		return true, uc.finish(ctx, job, grant, refusal)
	}
	if activationErr != nil {
		code := "SERVICE_UNAVAILABLE"
		if errors.Is(activationErr, domain.ErrInvalidGrant) {
			code = "INVALID_GRANT"
		}
		if errors.Is(activationErr, domain.ErrActivationUnresolved) {
			return true, errors.Join(activationErr, uc.jobs.Block(ctx, job, "INVALID_RESPONSE"))
		}
		return true, errors.Join(activationErr, uc.jobs.Retry(ctx, job, uc.retry, code))
	}
	return true, uc.finish(ctx, job, grant, nil)
}

func (uc *UseCase) finish(ctx context.Context, job model.ActivationJob, grant domain.Grant, refusal *model.ActivationRefusal) error {
	err := uc.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		// All writers lock assistance, assignment, then job, including close processing.
		request, err := uc.requests.Lock(ctx, job.Assignment.AssistanceID)
		if err != nil {
			return err
		}
		a, err := uc.assignments.LockOwned(ctx, job.Assignment.AgentID, job.Assignment.ID)
		if err != nil {
			return err
		}
		if request == nil || request.Lifecycle != domain.StatusOpen || a.Status != domain.StatusPendingActivation ||
			a.Version != job.Assignment.Version {
			return domain.ErrActivationLeaseLost
		}
		var result domain.Assignment
		code := ""
		if refusal != nil {
			code = refusal.Code
			result, err = a.RejectActivation(refusal.Reason)
		} else {
			result, err = a.Activate(*request, grant)
			if errors.Is(err, domain.ErrScopeChanged) {
				code = domain.ReasonScopeChanged
				result, err = a.RejectActivation(domain.ReasonScopeChanged)
			}
		}
		if err != nil {
			return err
		}
		owned, err := uc.jobs.Complete(ctx, job, code)
		if err != nil {
			return err
		}
		if !owned {
			return domain.ErrActivationLeaseLost
		}
		occurredAt, err := uc.assignments.SaveActivation(ctx, result)
		if err != nil {
			return err
		}
		return uc.events.AssignmentActivationFinished(ctx, result, occurredAt, job.Metadata)
	})
	if err != nil {
		return fmt.Errorf("finish activation: %w", err)
	}

	return nil
}
