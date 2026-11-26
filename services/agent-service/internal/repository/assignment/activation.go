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

func (r *Repository) SaveActivation(ctx context.Context, a domain.Assignment) (time.Time, error) {
	if a.Status == domain.StatusActivationRejected {
		return r.saveTerminal(ctx, a, []string{domain.StatusPendingActivation})
	}
	query, args, err := sq.Update("assignments").
		Set("status", a.Status).Set(versionColumn, a.Version).
		Set("grant_id", a.GrantID).Set("grant_version", a.GrantVersion).
		Set("updated_at", sq.Expr("greatest(clock_timestamp(), offered_at)")).
		Where(sq.Eq{"id": a.ID, versionColumn: a.Version - 1, statusColumn: domain.StatusPendingActivation}).
		Suffix("RETURNING updated_at").PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build assignment activation: %w", err)
	}
	q := transaction.QueryerFromContext(ctx, r.db)
	var occurredAt time.Time
	if err := q.QueryRow(ctx, query, args...).Scan(&occurredAt); err != nil {
		return time.Time{}, fmt.Errorf("save assignment activation: %w", err)
	}
	query, args, err = sq.Insert("assignment_audit").
		Columns("id", "assignment_id", "assignment_version", "action", "actor_type", "occurred_at").
		Values(uuid.New(), a.ID, a.Version, a.Status, "SYSTEM", occurredAt).PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build activation audit: %w", err)
	}
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return time.Time{}, fmt.Errorf("audit assignment activation: %w", err)
	}
	return occurredAt, nil
}

// SaveGrantActivation runs under the assistance and assignment locks. Unlike an
// HTTP attempt, the authoritative event may complete any live job lease.
func (r *Repository) SaveGrantActivation(ctx context.Context, a domain.Assignment) (time.Time, error) {
	var rebind bool
	err := transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, `SELECT status='ACTIVE' FROM assignments WHERE id=$1`, a.ID).Scan(&rebind)
	if err != nil {
		return time.Time{}, err
	}
	if rebind {
		var at time.Time
		err := transaction.QueryerFromContext(ctx, r.db).QueryRow(ctx, `UPDATE assignments SET application_id=$2,request_version=$3,grant_version=$4,version=$5,updated_at=greatest(clock_timestamp(),offered_at) WHERE id=$1 AND version=$5-1 AND status='ACTIVE' RETURNING updated_at`, a.ID, a.Scope.ApplicationID, a.RequestVersion, a.GrantVersion, a.Version).Scan(&at)
		if err != nil {
			return time.Time{}, err
		}
		_, err = transaction.QueryerFromContext(ctx, r.db).Exec(ctx, `INSERT INTO assignment_audit(id,assignment_id,assignment_version,action,actor_type,occurred_at) VALUES($1,$2,$3,'SCOPE_CHANGED','SYSTEM',$4)`, uuid.New(), a.ID, a.Version, at)
		return at, err
	}

	query, args, err := sq.Update("activation_jobs").
		Set("completed_at", sq.Expr("clock_timestamp()")).Set("lease_until", nil).
		Set("blocked_at", nil).Set("last_error_code", nil).
		Where(sq.Eq{"assignment_id": a.ID, "completed_at": nil}).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return time.Time{}, fmt.Errorf("build grant job completion: %w", err)
	}
	tag, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...)
	if err != nil {
		return time.Time{}, fmt.Errorf("complete grant activation job: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return time.Time{}, domain.ErrEventConflict
	}
	return r.SaveActivation(ctx, a)
}
