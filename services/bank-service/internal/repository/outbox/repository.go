package outboxrepository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

type Event struct {
	ID               uuid.UUID
	Topic            string
	AggregateID      string
	AggregateVersion int64
	Payload          []byte
	LeaseUntil       time.Time
	Attempts         int
	Traceparent      string
	Tracestate       string
}

type Repository struct {
	db   transaction.Queryer
	loan bool
}

func New(db transaction.Queryer) *Repository {
	return &Repository{db: db}
}

func NewLoan(db transaction.Queryer) *Repository { return &Repository{db: db, loan: true} }

func (r *Repository) ClaimNext(ctx context.Context) (Event, bool, error) {
	var event Event
	err := r.db.QueryRow(ctx, r.query(claimNextQuery)).Scan(
		&event.ID, &event.Topic, &event.AggregateID, &event.AggregateVersion,
		&event.Payload, &event.LeaseUntil, &event.Attempts, &event.Traceparent, &event.Tracestate,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Event{}, false, nil
	}
	if err != nil {
		return Event{}, false, fmt.Errorf("claim outbox event: %w", err)
	}
	return event, true, nil
}

func (r *Repository) MarkPublished(ctx context.Context, event Event) (bool, error) {
	result, err := r.db.Exec(ctx, r.query(markPublishedQuery), event.ID, event.LeaseUntil)
	if err != nil {
		return false, fmt.Errorf("mark outbox event published: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

func (r *Repository) Release(ctx context.Context, event Event) error {
	_, err := r.db.Exec(ctx, r.query(releaseQuery), event.ID, event.LeaseUntil)
	if err != nil {
		return fmt.Errorf("release outbox event: %w", err)
	}
	return nil
}

func (r *Repository) query(value string) string {
	if r.loan {
		return strings.ReplaceAll(value, "outbox", "loan_outbox")
	}
	return value
}
