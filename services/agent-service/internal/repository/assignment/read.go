package assignmentrepository

import (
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

func readQuery(agentID uuid.UUID) sq.SelectBuilder {
	return sq.Select(
		"id", "assistance_id", "assistance_request_id", "org_id", "need_id",
		"application_id", "request_version", "agent_id", "version", "status",
		"offered_at", "expires_at", "grant_id", "grant_version", "reason",
		"COALESCE((SELECT jsonb_agg(item) FROM jsonb_array_elements((SELECT milestones FROM assistance_requests WHERE assistance_id=assignments.assistance_id)) item WHERE item->>'agent_id'=assignments.agent_id::text),'[]'::jsonb)",
	).From("assignments").Where(sq.Eq{"agent_id": agentID}).PlaceholderFormat(sq.Dollar)
}

func scanAssignment(row pgx.Row) (domain.Assignment, error) {
	var assignment domain.Assignment
	var reason *string
	err := row.Scan(
		&assignment.ID, &assignment.AssistanceID, &assignment.RequestID, &assignment.OrgID,
		&assignment.Scope.NeedID, &assignment.Scope.ApplicationID, &assignment.RequestVersion,
		&assignment.AgentID, &assignment.Version, &assignment.Status, &assignment.OfferedAt,
		&assignment.ExpiresAt, &assignment.GrantID, &assignment.GrantVersion, &reason, &assignment.History,
	)
	if reason != nil {
		assignment.Reason = *reason
	}

	return assignment, err
}

func (r *Repository) Get(ctx context.Context, agentID, assignmentID uuid.UUID) (domain.Assignment, error) {
	query, args, err := readQuery(agentID).Where(sq.Eq{"id": assignmentID}).ToSql()
	if err != nil {
		return domain.Assignment{}, fmt.Errorf("build assignment query: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	assignment, err := scanAssignment(q.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Assignment{}, domain.ErrAssignmentNotFound
	}

	if err != nil {
		return domain.Assignment{}, fmt.Errorf("read assignment: %w", err)
	}

	return assignment, nil
}

func (r *Repository) List(ctx context.Context, filter model.AssignmentFilter) ([]domain.Assignment, error) {
	limit := filter.Limit
	if limit < 1 || limit > 100 {
		return nil, domain.ErrInvalidAssignmentQuery
	}

	builder := readQuery(filter.AgentID).OrderBy("offered_at ASC", "id ASC").
		Limit(uint64(limit) + 1)
	if filter.Status != "" {
		builder = builder.Where(sq.Eq{statusColumn: filter.Status})
	}

	if filter.After != nil {
		builder = builder.Where(sq.Expr("(offered_at, id) > (?, ?)", filter.After.OfferedAt, filter.After.ID))
	}

	query, args, err := builder.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build assignments page query: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	rows, err := q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query assignments page: %w", err)
	}
	defer rows.Close()

	assignments := make([]domain.Assignment, 0, filter.Limit+1)
	for rows.Next() {
		assignment, err := scanAssignment(rows)
		if err != nil {
			return nil, fmt.Errorf("read assignment page row: %w", err)
		}

		assignments = append(assignments, assignment)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read assignments page: %w", err)
	}

	return assignments, nil
}
