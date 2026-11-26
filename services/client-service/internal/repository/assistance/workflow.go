package assistance

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
)

func LockWorkflow(ctx context.Context, tx pgx.Tx, org, id uuid.UUID) (api.Assistance, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+mutationFields+` FROM client_assistances WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org))
}

func PublishWorkflow(ctx context.Context, tx pgx.Tx, a api.Assistance, key uuid.UUID, g *api.Grant) error {
	return recordEvent(ctx, tx, a, key, g)
}

func CompleteWorkflow(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason api.AssistanceCloseReason, key uuid.UUID) (api.Assistance, error) {
	return closeRequest(ctx, tx, id, reason, key)
}

func CloseApplication(ctx context.Context, tx transaction, application uuid.UUID, reason api.AssistanceCloseReason, key uuid.UUID) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM client_assistances WHERE application_id=$1 AND closed_at IS NULL FOR UPDATE`, application).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = closeRequest(ctx, tx, id, reason, key)
	return err
}
