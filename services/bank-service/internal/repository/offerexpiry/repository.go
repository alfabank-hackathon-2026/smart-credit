package offerexpiryrepository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	assessmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
)

type Repository struct {
	db           transaction.Queryer
	transactions *transaction.Manager
}

func New(db transaction.Queryer, transactions *transaction.Manager) *Repository {
	return &Repository{db: db, transactions: transactions}
}

func (r *Repository) RunOnce(ctx context.Context) (bool, error) {
	var expired bool
	err := r.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		q := transaction.QueryerFromContext(ctx, r.db)
		if changed, err := counteroffer.ExpireOne(ctx, q, time.Now().UTC()); err != nil {
			return err
		} else if changed {
			expired = true
			return nil
		}
		var caseID, offerID uuid.UUID
		var version int64
		var now time.Time
		var traceparent, tracestate string
		err := q.QueryRow(ctx, `SELECT c.id,c.version,o.id,clock_timestamp() FROM cases c JOIN offers o ON o.case_id=c.id
 WHERE c.status='OFFER_ACCEPTED' AND c.loan_id IS NULL AND o.status='ACCEPTED'
 AND o.credit_terms->>'schedule_date' IS NOT NULL
 AND o.credit_terms->'payment_schedule'->0->>'due_date' <= to_char(clock_timestamp() AT TIME ZONE 'UTC','YYYY-MM-DD')
 ORDER BY c.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED`).Scan(&caseID, &version, &offerID, &now)
		if err == nil {
			expired = true
			return assessmentrepository.RequireScheduleReview(ctx, q, caseID, offerID, version, now)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = q.QueryRow(ctx, claimExpiredOfferQuery).Scan(&caseID, &version, &offerID, &now, &traceparent, &tracestate)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim expired offer: %w", err)
		}
		telemetry.LinkCase(ctx, caseID.String(), traceparent, tracestate)
		result, err := q.Exec(ctx, expireOfferQuery, offerID, caseID, now)
		if err != nil {
			return fmt.Errorf("expire offer: %w", err)
		}
		if result.RowsAffected() == 0 {
			return nil
		}
		var newVersion int64
		err = q.QueryRow(ctx, expireCaseQuery, caseID, version, now).Scan(&newVersion)
		if err != nil {
			return fmt.Errorf("expire case: %w", err)
		}
		if _, err := q.Exec(ctx, insertExpiryAuditQuery, uuid.New(), caseID, newVersion, offerID, now); err != nil {
			return fmt.Errorf("audit offer expiry: %w", err)
		}
		eventID := uuid.New()
		payload, err := publicstate.OfferResponse(eventID, caseID, newVersion, now, "OfferExpired")
		if err != nil {
			return fmt.Errorf("encode offer expiry: %w", err)
		}
		if _, err := publicstate.Publish(ctx, q, eventID, caseID.String(), newVersion, payload); err != nil {
			return fmt.Errorf("write offer expiry outbox: %w", err)
		}
		expired = true
		return nil
	})
	return expired && err == nil, err
}
