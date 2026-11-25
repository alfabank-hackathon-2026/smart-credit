package activationrepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Repository struct{ db transaction.Queryer }

func New(db transaction.Queryer) *Repository { return &Repository{db: db} }

func (r *Repository) ClaimNext(ctx context.Context, lease time.Duration) (model.ActivationJob, bool, error) {
	candidate := sq.Select("assignment_id").From("activation_jobs").
		Where(sq.Eq{"completed_at": nil, "blocked_at": nil}).Where("available_at <= clock_timestamp()").
		Where("(lease_until IS NULL OR lease_until <= clock_timestamp())").
		OrderBy("available_at", "assignment_id").Limit(1).Suffix("FOR UPDATE SKIP LOCKED")
	query, args, err := sq.Update("activation_jobs j").PrefixExpr(sq.Expr("WITH candidate AS (?)", candidate)).
		Set("lease_until", sq.Expr("clock_timestamp() + ? * interval '1 microsecond'", lease.Microseconds())).
		Set("attempts", sq.Expr("j.attempts + 1")).From("candidate, assignments a").
		Where("j.assignment_id = candidate.assignment_id AND a.id = j.assignment_id").
		Suffix(`RETURNING j.assignment_id, a.agent_id, a.assistance_id, j.idempotency_key, j.attempts, j.lease_until,
   coalesce(j.traceparent, ''), coalesce(j.tracestate, '')`).PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return model.ActivationJob{}, false, fmt.Errorf("build activation claim: %w", err)
	}

	var job model.ActivationJob
	err = transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, query, args...).Scan(
		&job.Assignment.ID, &job.Assignment.AgentID, &job.Assignment.AssistanceID, &job.Key,
		&job.Attempts, &job.LeaseUntil, &job.Metadata.Traceparent, &job.Metadata.Tracestate,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.ActivationJob{}, false, nil
	}

	if err != nil {
		return model.ActivationJob{}, false, fmt.Errorf("claim activation job: %w", err)
	}

	job.Metadata.CorrelationID = job.Assignment.ID.String()
	return job, true, nil
}

func owner(job model.ActivationJob) sq.Eq {
	return sq.Eq{
		"assignment_id": job.Assignment.ID, "attempts": job.Attempts,
		"lease_until": job.LeaseUntil, "completed_at": nil,
	}
}

// Complete must run in the transaction that saves the assignment and its event.
// The attempt counter fences previous owners even if lease timestamps coincide.
func (r *Repository) Complete(ctx context.Context, job model.ActivationJob, code string) (bool, error) {
	query, args, err := sq.Update("activation_jobs").
		Set("completed_at", sq.Expr("clock_timestamp()")).Set("lease_until", nil).
		Set("last_error_code", errorCode(code)).Where(owner(job)).Where("lease_until > clock_timestamp()").
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return false, fmt.Errorf("build activation completion: %w", err)
	}
	tag, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("complete activation job: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *Repository) Retry(ctx context.Context, job model.ActivationJob, delay time.Duration, code string) error {
	query, args, err := sq.Update("activation_jobs").
		Set("available_at", sq.Expr("clock_timestamp() + ? * interval '1 microsecond'", delay.Microseconds())).
		Set("lease_until", nil).Set("last_error_code", errorCode(code)).
		Where(owner(job)).Where("lease_until > clock_timestamp()").PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build activation retry: %w", err)
	}
	tag, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("schedule activation retry: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrActivationLeaseLost
	}

	return nil
}

func errorCode(code string) any {
	if code == "" {
		return nil
	}
	return code
}

func (r *Repository) Block(ctx context.Context, job model.ActivationJob, code string) error {
	query, args, err := sq.Update("activation_jobs").
		Set("blocked_at", sq.Expr("clock_timestamp()")).Set("lease_until", nil).
		Set("last_error_code", code).Where(owner(job)).Where("lease_until > clock_timestamp()").
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build activation block: %w", err)
	}
	tag, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("block activation job: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrActivationLeaseLost
	}

	return nil
}
