package assignmentrepository

import (
	"context"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
)

const versionColumn = "version"

const statusColumn = "status"

type Repository struct {
	db transaction.Queryer
}

func New(db transaction.Queryer) *Repository {
	return &Repository{db: db}
}

func (r *Repository) LockLive(ctx context.Context, assistanceID uuid.UUID) ([]domain.Assignment, error) {
	query, args, err := sq.Select(
		"id",
		"assistance_id",
		"assistance_request_id",
		"org_id",
		"need_id",
		"application_id",
		"request_version",
		"agent_id",
		versionColumn,
		"status",
		"offered_at",
		"expires_at",
		"grant_id",
		"grant_version",
	).From("assignments").
		Where(sq.Eq{"assistance_id": assistanceID, statusColumn: []string{"OFFERED", "PENDING_ACTIVATION", "ACTIVE"}}).
		OrderBy("id").
		Suffix("FOR UPDATE").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build live assignments query: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("lock live assignments: %w", err)
	}
	defer rows.Close()

	var result []domain.Assignment
	for rows.Next() {
		var a domain.Assignment

		if err := rows.Scan(
			&a.ID, &a.AssistanceID, &a.RequestID, &a.OrgID, &a.Scope.NeedID, &a.Scope.ApplicationID, &a.RequestVersion,
			&a.AgentID, &a.Version, &a.Status, &a.OfferedAt, &a.ExpiresAt, &a.GrantID, &a.GrantVersion,
		); err != nil {
			return nil, fmt.Errorf("read live assignment: %w", err)
		}

		result = append(result, a)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read live assignments: %w", err)
	}

	return result, nil
}

func (r *Repository) SaveClosed(ctx context.Context, a domain.Assignment) (time.Time, error) {
	return r.saveTerminal(ctx, a, []string{domain.StatusOffered, domain.StatusPendingActivation, "ACTIVE"})
}

func (r *Repository) saveTerminal(ctx context.Context, a domain.Assignment, expectedStatuses []string) (time.Time, error) {
	query, args, err := sq.Update("assignments").
		Set("status", a.Status).Set("application_id", a.Scope.ApplicationID).Set("request_version", a.RequestVersion).
		Set(versionColumn, a.Version).
		Set("reason", a.Reason).
		Set("slot_no", nil).
		Set("grant_id", a.GrantID).Set("grant_version", a.GrantVersion).
		Set("updated_at", sq.Expr("greatest(clock_timestamp(), offered_at)")).
		Where(sq.Eq{"id": a.ID, versionColumn: a.Version - 1, statusColumn: expectedStatuses}).
		Suffix("RETURNING updated_at").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build assignment update: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	var occurredAt time.Time
	if err := q.QueryRow(ctx, query, args...).Scan(&occurredAt); err != nil {
		return time.Time{}, fmt.Errorf("save terminal assignment: %w", err)
	}

	query, args, err = sq.Update("activation_jobs").
		Set("completed_at", occurredAt).
		Set("lease_until", nil).
		Where(sq.Eq{"assignment_id": a.ID, "completed_at": nil}).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build activation job update: %w", err)
	}

	if _, err := q.Exec(ctx, query, args...); err != nil {
		return time.Time{}, fmt.Errorf("complete cancelled activation job: %w", err)
	}

	query, args, err = sq.Insert("assignment_audit").
		Columns("id", "assignment_id", "assignment_version", "action", "actor_type", "occurred_at").
		Values(uuid.New(), a.ID, a.Version, a.Status, "SYSTEM", occurredAt).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build assignment audit insert: %w", err)
	}

	if _, err := q.Exec(ctx, query, args...); err != nil {
		return time.Time{}, fmt.Errorf("audit terminal assignment: %w", err)
	}

	return occurredAt, nil
}
