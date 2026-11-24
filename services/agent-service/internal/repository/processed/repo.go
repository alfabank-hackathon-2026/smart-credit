package processedrepository

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Repository struct {
	db transaction.Queryer
}

func New(db transaction.Queryer) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Reserve(ctx context.Context, event model.AssistanceEvent) (bool, error) {
	query, args, err := sq.Insert("processed_events").
		Columns("event_id", "aggregate_id", "aggregate_version", "payload_hash").
		Values(event.Metadata.ID, event.Snapshot.ID, event.Snapshot.ClientEventVersion, event.Metadata.PayloadHash[:]).
		Suffix("ON CONFLICT DO NOTHING").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build processed event insert: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	tag, err := q.Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("reserve assistance event: %w", err)
	}

	if tag.RowsAffected() == 1 {
		return true, nil
	}

	query, args, err = sq.Select("aggregate_id", "aggregate_version", "payload_hash").
		From("processed_events").
		Where(sq.Eq{"event_id": event.Metadata.ID}).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build duplicate event query: %w", err)
	}

	var aggregateID uuid.UUID
	var version int64
	var hash []byte
	err = q.QueryRow(ctx, query, args...).Scan(&aggregateID, &version, &hash)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, domain.ErrEventConflict
	}

	if err != nil {
		return false, fmt.Errorf("read duplicate assistance event: %w", err)
	}

	if aggregateID != event.Snapshot.ID || version != event.Snapshot.ClientEventVersion || !bytes.Equal(hash, event.Metadata.PayloadHash[:]) {
		return false, domain.ErrEventConflict
	}

	return false, nil
}
