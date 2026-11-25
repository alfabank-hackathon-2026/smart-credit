package idempotencyrepository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"

	sq "github.com/Masterminds/squirrel"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Repository struct{ db transaction.Queryer }

func New(db transaction.Queryer) *Repository { return &Repository{db: db} }

func commandRoute(cmd model.AssignmentCommand) string {
	return "POST /agent/assignments/" + cmd.AssignmentID.String() + "/" + cmd.Action
}

func (r *Repository) Reserve(ctx context.Context, cmd model.AssignmentCommand) (*domain.Assignment, error) {
	digest := sha256.Sum256([]byte(strconv.FormatInt(cmd.Version, 10)))
	status := 200
	if cmd.Action == domain.ActionAccept {
		status = 202
	}

	query, args, err := sq.Insert("idempotency_keys").
		Columns("actor_id", "route", "idempotency_key", "request_hash", "response_status", "response_body", "expires_at").
		Values(cmd.AgentID, commandRoute(cmd), cmd.Key, digest[:], status, "{}", sq.Expr("now() + interval '24 hours'")).
		Suffix("ON CONFLICT DO NOTHING").PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return nil, fmt.Errorf("build command reservation: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	tag, err := q.Exec(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("reserve command: %w", err)
	}

	if tag.RowsAffected() != 0 {
		return nil, nil
	}

	query, args, err = sq.Select("request_hash", "response_body").From("idempotency_keys").
		Where(sq.Eq{"actor_id": cmd.AgentID, "route": commandRoute(cmd), "idempotency_key": cmd.Key}).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return nil, fmt.Errorf("build saved response query: %w", err)
	}

	var hash, body []byte
	if err := q.QueryRow(ctx, query, args...).Scan(&hash, &body); err != nil {
		return nil, fmt.Errorf("read saved command: %w", err)
	}

	if !bytes.Equal(hash, digest[:]) {
		return nil, domain.ErrIdempotencyConflict
	}

	var assignment domain.Assignment
	if err := json.Unmarshal(body, &assignment); err != nil {
		return nil, fmt.Errorf("decode saved assignment: %w", err)
	}

	return &assignment, nil
}

func (r *Repository) Complete(ctx context.Context, cmd model.AssignmentCommand, a domain.Assignment) error {
	body, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("encode assignment response: %w", err)
	}
	headers, err := json.Marshal(map[string]string{
		"ETag":          `"` + strconv.FormatInt(a.Version, 10) + `"`,
		"Cache-Control": "no-store",
	})
	if err != nil {
		return fmt.Errorf("encode response headers: %w", err)
	}

	query, args, err := sq.Update("idempotency_keys").
		Set("response_body", body).Set("response_headers", headers).Set("assignment_id", a.ID).
		Where(sq.Eq{"actor_id": cmd.AgentID, "route": commandRoute(cmd), "idempotency_key": cmd.Key}).
		PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build saved response update: %w", err)
	}

	if _, err := transaction.QueryerFromContext(ctx, r.db).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("save command response: %w", err)
	}

	return nil
}
