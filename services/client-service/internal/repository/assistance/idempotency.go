package assistance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

// Reserve the key before locking the business object. Concurrent retries wait for
// the original transaction and read its committed response under READ COMMITTED.
func execute[T any](ctx context.Context, db *pgxpool.Pool, cmd model.AssistanceCommand, route string, responseStatus int, input any, checkReplay func(context.Context, pgx.Tx, T) error, run func(pgx.Tx) (T, error)) (T, error) {
	var result T
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	digest := sha256.Sum256(raw)
	route = "assistance/" + cmd.Actor.OrgID.String() + "/" + route
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at)
        VALUES ($1,$2,$3,$4,$5,'{}',now()+interval '24 hours') ON CONFLICT DO NOTHING`, cmd.Actor.UserID, route, cmd.Key, digest[:], responseStatus)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var hash, body []byte
			err = tx.QueryRow(ctx, `SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, cmd.Actor.UserID, route, cmd.Key).Scan(&hash, &body)
			if err != nil {
				return err
			}
			if !bytes.Equal(hash, digest[:]) {
				return domain.ErrIdempotencyConflict
			}
			if err = json.Unmarshal(body, &result); err != nil {
				return err
			}
			if checkReplay != nil {
				return checkReplay(ctx, tx, result)
			}
			return nil
		}
		result, err = run(tx)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE idempotency_keys SET response_body=$4 WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, cmd.Actor.UserID, route, cmd.Key, result)
		return err
	})
	return result, err
}

func checkRequestReplay(ctx context.Context, tx pgx.Tx, a api.Assistance) error {
	if a.Scope.ApplicationId == nil {
		return nil
	}
	var deleted bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM deleted_drafts WHERE org_id=$1 AND application_id=$2
	)`, a.OrgId, *a.Scope.ApplicationId).Scan(&deleted)
	if err != nil {
		return err
	}
	if deleted {
		return domain.ErrAssistanceDraftDeleted
	}
	return nil
}
