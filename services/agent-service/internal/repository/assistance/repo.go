package assistancerepository

import (
	"context"
	"errors"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
)

type Repository struct {
	db transaction.Queryer
}

func New(db transaction.Queryer) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Lock(ctx context.Context, id uuid.UUID) (*domain.Assistance, error) {
	query, args, err := sq.Select().
		Column(sq.Expr("pg_advisory_xact_lock(hashtextextended(?::text, 0))", id.String())).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build assistance lock: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return nil, fmt.Errorf("lock assistance aggregate: %w", err)
	}

	query, args, err = sq.Select(
		"assistance_id",
		"assistance_request_id",
		"org_id",
		"need_id",
		"application_id",
		"request_version",
		"consent_version",
		"client_event_version",
		"lifecycle",
		"created_at",
		"closed_at",
		"close_reason",
	).From("assistance_requests").
		Where(sq.Eq{"assistance_id": id}).
		Suffix("FOR UPDATE").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build assistance projection query: %w", err)
	}

	var a domain.Assistance
	err = q.QueryRow(ctx, query, args...).Scan(
		&a.ID, &a.RequestID, &a.OrgID, &a.Scope.NeedID, &a.Scope.ApplicationID, &a.RequestVersion,
		&a.ConsentVersion, &a.ClientEventVersion, &a.Lifecycle, &a.CreatedAt, &a.ClosedAt, &a.CloseReason,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read assistance projection: %w", err)
	}

	return &a, nil
}

func (r *Repository) Save(ctx context.Context, a domain.Assistance) error {
	if a.Milestones == nil {
		a.Milestones = []domain.AssistanceMilestone{}
	}
	query, args, err := sq.Insert("assistance_requests").
		Columns(
			"assistance_id",
			"assistance_request_id",
			"org_id",
			"need_id",
			"application_id",
			"request_version",
			"consent_version",
			"client_event_version",
			"lifecycle",
			"created_at",
			"closed_at",
			"close_reason",
			"milestones",
		).Values(
		a.ID, a.RequestID, a.OrgID, a.Scope.NeedID, a.Scope.ApplicationID, a.RequestVersion,
		a.ConsentVersion, a.ClientEventVersion, a.Lifecycle, a.CreatedAt, a.ClosedAt, a.CloseReason, a.Milestones,
	).Suffix(`ON CONFLICT (assistance_id) DO UPDATE SET
   application_id = EXCLUDED.application_id,
   request_version = EXCLUDED.request_version,
   consent_version = EXCLUDED.consent_version,
   client_event_version = EXCLUDED.client_event_version,
   lifecycle = EXCLUDED.lifecycle,
   closed_at = EXCLUDED.closed_at,
   close_reason = EXCLUDED.close_reason,
 milestones=CASE WHEN EXCLUDED.milestones='[]'::jsonb THEN assistance_requests.milestones ELSE EXCLUDED.milestones END`).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return fmt.Errorf("build assistance projection insert: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("save assistance projection: %w", err)
	}

	return nil
}
