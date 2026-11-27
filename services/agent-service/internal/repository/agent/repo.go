package agentrepository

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

type Repository struct {
	db                   transaction.Queryer
	reassignmentCooldown time.Duration
}

func New(db transaction.Queryer, reassignmentCooldown time.Duration) *Repository {
	return &Repository{db: db, reassignmentCooldown: reassignmentCooldown}
}

func (r *Repository) LockAvailable(
	ctx context.Context,
	assistanceID uuid.UUID,
	capacity int,
) (*model.AgentSlot, error) {
	const occupied = "(SELECT count(*) FROM assignments a WHERE a.agent_id = agents.id AND " +
		"a.slot_no IS NOT NULL)"
	query, args, err := sq.Select("agents.id").
		From("agents").
		LeftJoin(`LATERAL (SELECT agent_id, updated_at FROM assignments
    WHERE assistance_id = ? AND status IN ('DECLINED', 'EXPIRED')
    ORDER BY updated_at DESC, id DESC LIMIT 1) previous ON true`, assistanceID).
		Where(sq.Eq{"agents.is_active": true}).
		Where(sq.Lt{occupied: capacity}).
		Where(sq.Expr(`(agents.id IS DISTINCT FROM previous.agent_id OR
    previous.updated_at + ? * interval '1 microsecond' <= statement_timestamp())`, r.reassignmentCooldown.Microseconds())).
		OrderBy(
			"CASE WHEN agents.id = previous.agent_id THEN 1 ELSE 0 END",
			occupied,
			"(SELECT max(offered_at) FROM assignments a WHERE a.agent_id = agents.id) NULLS FIRST",
			"agents.id",
		).
		Limit(1).
		Suffix("FOR UPDATE OF agents SKIP LOCKED").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build available agent claim: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)

	var slot model.AgentSlot
	err = q.QueryRow(ctx, query, args...).Scan(&slot.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim available agent: %w", err)
	}

	query, args, err = sq.Select("count(*)").
		From("assignments").
		Where(sq.Eq{"agent_id": slot.AgentID}).
		Where("slot_no IS NOT NULL").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build occupied slots query: %w", err)
	}

	var occupiedCount int
	if err := q.QueryRow(ctx, query, args...).Scan(&occupiedCount); err != nil {
		return nil, fmt.Errorf("count occupied slots: %w", err)
	}

	if occupiedCount >= capacity {
		return nil, nil
	}

	slots := sq.Select().
		Column(sq.Expr("?::uuid", slot.AgentID)).
		Column(sq.Expr("generate_series(1, ?::integer)", capacity))
	query, args, err = sq.Insert("agent_slots").
		Columns("agent_id", "slot_no").
		Select(slots).
		Suffix("ON CONFLICT (agent_id, slot_no) DO NOTHING").
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build agent slots insert: %w", err)
	}

	if _, err := q.Exec(ctx, query, args...); err != nil {
		return nil, fmt.Errorf("ensure agent slots: %w", err)
	}

	query, args, err = sq.Select("s.slot_no").
		From("agent_slots s").
		Where(sq.Eq{"s.agent_id": slot.AgentID}).
		Where(sq.LtOrEq{"s.slot_no": capacity}).
		Where("NOT EXISTS (SELECT 1 FROM assignments a WHERE a.agent_id = s.agent_id AND " +
			"a.slot_no = s.slot_no)").
		OrderBy("s.slot_no").
		Limit(1).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build free slot query: %w", err)
	}

	if err := q.QueryRow(ctx, query, args...).Scan(&slot.Number); err != nil {
		return nil, fmt.Errorf("read free agent slot: %w", err)
	}

	return &slot, nil
}
