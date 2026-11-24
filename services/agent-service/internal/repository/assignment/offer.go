package assignmentrepository

import (
	"context"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
)

func (r *Repository) SaveOffered(ctx context.Context, a domain.Assignment, slot int) error {
	query, args, err := sq.Insert("assignments").
		Columns(
			"id",
			"assistance_id",
			"assistance_request_id",
			"org_id",
			"need_id",
			"application_id",
			"request_version",
			"agent_id",
			"slot_no",
			"version",
			"status",
			"offered_at",
			"expires_at",
			"updated_at",
		).
		Values(
			a.ID,
			a.AssistanceID,
			a.RequestID,
			a.OrgID,
			a.Scope.NeedID,
			a.Scope.ApplicationID,
			a.RequestVersion,
			a.AgentID,
			slot,
			a.Version,
			a.Status,
			a.OfferedAt,
			a.ExpiresAt,
			a.OfferedAt,
		).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return fmt.Errorf("build offered assignment insert: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	if _, err := q.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("save offered assignment: %w", err)
	}

	query, args, err = sq.Insert("assignment_audit").
		Columns("id", "assignment_id", "assignment_version", "action", "actor_type", "occurred_at").
		Values(uuid.New(), a.ID, a.Version, a.Status, "SYSTEM", a.OfferedAt).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return fmt.Errorf("build offer audit insert: %w", err)
	}

	if _, err := q.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("audit offered assignment: %w", err)
	}

	return nil
}
