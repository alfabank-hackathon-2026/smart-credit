package coins

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Repository struct {
	db transaction.Queryer
}

func New(db transaction.Queryer) *Repository { return &Repository{db: db} }

// List reads the balance and entries at one database snapshot, including on an empty page.
func (r *Repository) List(ctx context.Context, agent uuid.UUID, after *uuid.UUID, limit int) (model.CoinPage, error) {
	var page model.CoinPage
	if agent == uuid.Nil || limit < 1 || limit > 100 {
		return page, domain.ErrInvalidAssignmentQuery
	}
	var validCursor bool
	err := r.db.QueryRow(ctx, `
WITH anchor AS (
	SELECT occurred_at, id FROM agent_coin_ledger WHERE agent_id = $1 AND id = $2::uuid
), entries AS (
	SELECT id, assistance_id, application_id, stage, amount, reason, rule_version, occurred_at
	FROM agent_coin_ledger
	WHERE agent_id = $1 AND ($2::uuid IS NULL OR (occurred_at, id) < (SELECT occurred_at, id FROM anchor))
	ORDER BY occurred_at DESC, id DESC LIMIT $3
)
SELECT ($2::uuid IS NULL OR EXISTS (SELECT FROM anchor)),
       (SELECT COALESCE(sum(amount), 0) FROM agent_coin_ledger WHERE agent_id = $1),
       COALESCE((SELECT jsonb_agg(e ORDER BY e.occurred_at DESC, e.id DESC) FROM entries e), '[]'::jsonb)`,
		agent, after, limit+1).Scan(&validCursor, &page.Balance, &page.Entries)
	if err != nil {
		return model.CoinPage{}, fmt.Errorf("read agent coin ledger: %w", err)
	}
	if !validCursor {
		return model.CoinPage{}, domain.ErrInvalidAssignmentQuery
	}
	if len(page.Entries) > limit {
		page.Entries = page.Entries[:limit]
		next := page.Entries[limit-1].ID.String()
		page.Next = &next
	}
	return page, nil
}
