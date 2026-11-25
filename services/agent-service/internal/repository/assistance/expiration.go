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

func (r *Repository) LockNextExpiration(ctx context.Context) (*uuid.UUID, error) {
	// Lock only the assistance here. All assignment writers acquire this row first.
	query, args, err := sq.Select("r.assistance_id").
		From("assistance_requests r").
		Join("assignments a ON a.assistance_id = r.assistance_id").
		Where(sq.Eq{"r.lifecycle": domain.StatusOpen, "a.status": domain.StatusOffered}).
		Where("a.expires_at <= statement_timestamp()").
		OrderBy("a.expires_at", "a.id").
		Limit(1).
		Suffix("FOR UPDATE OF r SKIP LOCKED").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build expiration claim: %w", err)
	}

	var id uuid.UUID
	q := transaction.QueryerFromContext(ctx, r.db)
	if err := q.QueryRow(ctx, query, args...).Scan(&id); errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("claim expired offer assistance: %w", err)
	}

	return &id, nil
}
