package assignmentrepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func (r *Repository) LockOwned(ctx context.Context, agentID, assignmentID uuid.UUID) (domain.Assignment, error) {
	query, args, err := readQuery(agentID).Where(sq.Eq{"id": assignmentID}).Suffix("FOR UPDATE").ToSql()
	if err != nil {
		return domain.Assignment{}, fmt.Errorf("build owned assignment lock: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	assignment, err := scanAssignment(q.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Assignment{}, domain.ErrAssignmentNotFound
	}

	if err != nil {
		return domain.Assignment{}, fmt.Errorf("lock owned assignment: %w", err)
	}

	return assignment, nil
}

func (r *Repository) Now(ctx context.Context) (time.Time, error) {
	var now time.Time
	err := transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now)
	if err != nil {
		return time.Time{}, fmt.Errorf("read database clock: %w", err)
	}

	return now, nil
}

func (r *Repository) SaveResponse(ctx context.Context, a domain.Assignment, metadata model.EventMetadata) (time.Time, error) {
	builder := sq.Update("assignments").
		Set("status", a.Status).
		Set(versionColumn, a.Version).
		Set("updated_at", sq.Expr("greatest(clock_timestamp(), offered_at)")).
		Where(sq.Eq{"id": a.ID, "agent_id": a.AgentID, versionColumn: a.Version - 1, statusColumn: domain.StatusOffered})
	if a.Status == domain.StatusDeclined {
		builder = builder.Set("reason", a.Reason).Set("slot_no", nil)
	}

	query, args, err := builder.Suffix("RETURNING updated_at").PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build assignment response update: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	var occurredAt time.Time
	if err := q.QueryRow(ctx, query, args...).Scan(&occurredAt); err != nil {
		return time.Time{}, fmt.Errorf("save assignment response: %w", err)
	}

	query, args, err = sq.Insert("assignment_audit").
		Columns("id", "assignment_id", "assignment_version", "action", "actor_type", "actor_id", "occurred_at").
		Values(uuid.New(), a.ID, a.Version, a.Status, "AGENT", a.AgentID, occurredAt).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build response audit: %w", err)
	}

	if _, err := q.Exec(ctx, query, args...); err != nil {
		return time.Time{}, fmt.Errorf("audit assignment response: %w", err)
	}

	if a.Status == domain.StatusPendingActivation {
		if err := r.saveActivationJob(ctx, a.ID, occurredAt, metadata); err != nil {
			return time.Time{}, err
		}
	}

	return occurredAt, nil
}

func (r *Repository) saveActivationJob(ctx context.Context, id uuid.UUID, now time.Time, metadata model.EventMetadata) error {
	builder := sq.Insert("activation_jobs").
		Columns("assignment_id", "idempotency_key", "available_at", "created_at", "traceparent", "tracestate")
	var traceparent, tracestate *string
	if metadata.Traceparent != "" {
		traceparent = &metadata.Traceparent
		if metadata.Tracestate != "" {
			tracestate = &metadata.Tracestate
		}
	}

	query, args, err := builder.Values(id, uuid.New(), now, now, traceparent, tracestate).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build activation job: %w", err)
	}

	if _, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("save activation job: %w", err)
	}

	return nil
}
