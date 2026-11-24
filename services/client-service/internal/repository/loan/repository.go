package loan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

type DB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Begin(context.Context) (pgx.Tx, error)
}

type Repository struct{ db DB }

func New(db DB) *Repository { return &Repository{db: db} }

func (r *Repository) List(ctx context.Context, orgID uuid.UUID, status common.LoanStatus, after *loanusecase.Position, limit int) ([]common.Loan, int64, error) {
	var openedAt *time.Time
	var id *uuid.UUID
	if after != nil {
		openedAt = &after.At
		id = &after.ID
	}
	var loans []common.Loan
	var revision int64
	err := r.db.QueryRow(ctx, `
		WITH page AS (
		    SELECT loan, opened_at, id FROM client_loans
		    WHERE org_id = $1 AND ($2::text = '' OR status = $2)
		      AND ($3::timestamptz IS NULL OR (opened_at, id) > ($3::timestamptz, $4::uuid))
		    ORDER BY opened_at, id LIMIT $5
		)
		SELECT COALESCE((SELECT version FROM client_loan_list_versions WHERE org_id = $1), 0),
		       COALESCE(jsonb_agg(loan ORDER BY opened_at, id), '[]'::jsonb)
		FROM page`, orgID, status, openedAt, id, limit).Scan(&revision, &loans)
	if err != nil {
		return nil, 0, fmt.Errorf("list client loans: %w", err)
	}
	return loans, revision, nil
}

func (r *Repository) Get(ctx context.Context, orgID, id uuid.UUID) (model.LoanSnapshot, error) {
	var snapshot model.LoanSnapshot
	var pendingTranches []common.TrancheRequest
	var pendingRepayments []common.Repayment
	err := r.db.QueryRow(ctx, `
		SELECT loan, history,
		    (SELECT jsonb_agg(payload) FROM client_loan_pending_requests p WHERE p.loan_id = l.id AND p.kind = 'TRANCHE'),
		    (SELECT jsonb_agg(payload) FROM client_loan_pending_requests p WHERE p.loan_id = l.id AND p.kind = 'REPAYMENT')
		FROM client_loans l WHERE l.org_id = $1 AND l.id = $2`, orgID, id).
		Scan(&snapshot.Loan, &snapshot.History, &pendingTranches, &pendingRepayments)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.LoanSnapshot{}, loanusecase.ErrNotFound
	}
	if err != nil {
		return model.LoanSnapshot{}, fmt.Errorf("read client loan: %w", err)
	}
	snapshot.History.Tranches = mergePending(snapshot.History.Tranches, pendingTranches, func(row common.TrancheRequest) uuid.UUID { return row.Id })
	snapshot.History.Repayments = mergePending(snapshot.History.Repayments, pendingRepayments, func(row common.Repayment) uuid.UUID { return row.Id })
	return snapshot, nil
}

func mergePending[T any](bank, local []T, id func(T) uuid.UUID) []T {
	seen := make(map[uuid.UUID]bool, len(bank))
	for _, row := range bank {
		seen[id(row)] = true
	}
	for _, row := range local {
		if !seen[id(row)] {
			bank = append(bank, row)
		}
	}
	return bank
}
