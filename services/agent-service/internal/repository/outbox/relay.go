package outboxrepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func (r *Repository) ClaimNext(ctx context.Context, lease time.Duration) (model.OutboxEvent, bool, error) {
	earlier := sq.Select("1").From("outbox earlier").
		Where("earlier.producer = pending.producer").
		Where("earlier.aggregate_type = pending.aggregate_type").
		Where("earlier.aggregate_id = pending.aggregate_id").
		Where("earlier.aggregate_version < pending.aggregate_version").
		Where(sq.Eq{"earlier.published_at": nil})
	candidate := sq.Select("pending.event_id").From("outbox pending").
		Where(sq.Eq{"pending.published_at": nil}).
		Where("(pending.lease_until IS NULL OR pending.lease_until <= clock_timestamp())").
		Where(sq.Expr("NOT EXISTS (?)", earlier)).
		OrderBy("pending.created_at", "pending.event_id").Limit(1).
		Suffix("FOR UPDATE OF pending SKIP LOCKED")
	query, args, err := sq.Update("outbox current").
		PrefixExpr(sq.Expr("WITH candidate AS (?)", candidate)).
		Set("lease_until", sq.Expr("clock_timestamp() + ? * interval '1 microsecond'", lease.Microseconds())).
		Set("attempts", sq.Expr("current.attempts + 1")).From("candidate").
		Where("current.event_id = candidate.event_id").
		Suffix(`RETURNING current.event_id, current.topic, current.aggregate_id, current.aggregate_version,
   current.payload, current.lease_until, current.attempts,
   coalesce(current.headers->>'traceparent', ''), coalesce(current.headers->>'tracestate', '')`).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return model.OutboxEvent{}, false, fmt.Errorf("build outbox claim: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	var event model.OutboxEvent
	err = q.QueryRow(ctx, query, args...).Scan(
		&event.ID, &event.Topic, &event.AggregateID, &event.AggregateVersion,
		&event.Payload, &event.LeaseUntil, &event.Attempts, &event.Traceparent, &event.Tracestate,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.OutboxEvent{}, false, nil
	}

	if err != nil {
		return model.OutboxEvent{}, false, fmt.Errorf("claim outbox event: %w", err)
	}

	return event, true, nil
}

func leaseOwner(event model.OutboxEvent) sq.Eq {
	return sq.Eq{
		"event_id": event.ID, "attempts": event.Attempts,
		"lease_until": event.LeaseUntil, "published_at": nil,
	}
}

func (r *Repository) MarkPublished(ctx context.Context, event model.OutboxEvent) (bool, error) {
	query, args, err := sq.Update("outbox").
		Set("published_at", sq.Expr("clock_timestamp()")).Set("lease_until", nil).
		Where(leaseOwner(event)).Where("lease_until > clock_timestamp()").
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return false, fmt.Errorf("build outbox acknowledgement: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	tag, err := q.Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("acknowledge outbox event: %w", err)
	}

	return tag.RowsAffected() == 1, nil
}

func (r *Repository) Release(ctx context.Context, event model.OutboxEvent, retryDelay time.Duration) error {
	query, args, err := sq.Update("outbox").
		Set("lease_until", sq.Expr("clock_timestamp() + ? * interval '1 microsecond'", retryDelay.Microseconds())).
		Where(leaseOwner(event)).PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build outbox retry: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("release outbox event: %w", err)
	}

	return nil
}
