package assistancerepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func (r *Repository) LockNext(ctx context.Context) (*model.QueuedAssistance, error) {
	// Do not redispatch the same stale projection after an authoritative refusal.
	// SCOPE_CHANGED can become eligible again when B1 publishes a newer request version.
	rejected := sq.Select("1").From("assignments rejected").
		Where("rejected.assistance_id = r.assistance_id").
		Where(sq.Eq{"rejected.status": "ACTIVATION_REJECTED"}).
		Where("rejected.request_version >= r.request_version")
	query, args, err := sq.Select(
		"r.assistance_id",
		"r.assistance_request_id",
		"r.org_id",
		"r.need_id",
		"r.application_id",
		"r.request_version",
		"r.consent_version",
		"r.client_event_version",
		"r.lifecycle",
		"r.created_at",
		"clock_timestamp()",
	).
		From("assistance_requests r").
		Where(sq.Eq{"r.lifecycle": "OPEN"}).
		Where("r.next_attempt_at <= statement_timestamp()").
		Where(sq.Expr("NOT EXISTS (?)", rejected)).
		Where("NOT EXISTS (SELECT 1 FROM assignments a WHERE a.assistance_id = "+
			"r.assistance_id AND a.slot_no IS NOT NULL)").
		OrderBy("r.next_attempt_at", "r.queued_at", "r.assistance_id").
		Limit(1).
		Suffix("FOR UPDATE OF r SKIP LOCKED").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build queue claim: %w", err)
	}

	var result model.QueuedAssistance
	a := &result.Request
	q := transaction.QueryerFromContext(ctx, r.db)
	err = q.QueryRow(ctx, query, args...).
		Scan(&a.ID, &a.RequestID, &a.OrgID, &a.Scope.NeedID, &a.Scope.ApplicationID,
			&a.RequestVersion, &a.ConsentVersion, &a.ClientEventVersion, &a.Lifecycle, &a.CreatedAt, &result.Now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim queued assistance: %w", err)
	}

	return &result, nil
}

func (r *Repository) Postpone(ctx context.Context, id uuid.UUID, delay time.Duration) error {
	query, args, err := sq.Update("assistance_requests").
		Set("next_attempt_at", sq.Expr("clock_timestamp() + ? * interval '1 microsecond'", delay.Microseconds())).
		Where(sq.Eq{"assistance_id": id, "lifecycle": "OPEN"}).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return fmt.Errorf("build queue retry update: %w", err)
	}

	if _, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("postpone queued assistance: %w", err)
	}

	return nil
}
