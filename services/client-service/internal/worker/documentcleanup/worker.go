package documentcleanup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

type Worker struct {
	db      *pgxpool.Pool
	storage storage.Store
}

func New(db *pgxpool.Pool, store storage.Store) *Worker { return &Worker{db: db, storage: store} }
func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		cleaned, err := telemetry.Work(ctx, logger, "documentcleanup", w.CleanOne)
		if err == nil && cleaned {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) CleanOne(ctx context.Context) (bool, error) {
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Expire temporary metadata before selecting objects. Concurrent readers and
	// reviewers hold row locks, so expiration and confirmation serialize.
	if _, err := tx.Exec(ctx, `WITH expired AS (
  DELETE FROM assistance_prepared_documents WHERE applied_at IS NULL AND expires_at<=now() RETURNING storage_bucket,storage_key
 ) UPDATE document_objects o SET delete_requested_at=now() FROM expired d WHERE o.bucket=d.storage_bucket AND o.object_key=d.storage_key`); err != nil {
		return false, err
	}
	var bucket, key string
	err = tx.QueryRow(ctx, `SELECT o.bucket,o.object_key FROM document_objects o
 WHERE o.deleted_at IS NULL AND o.bucket<>'' AND (o.delete_requested_at IS NOT NULL OR o.created_at<now()-interval '1 hour')
 AND NOT EXISTS(SELECT 1 FROM application_documents d WHERE d.storage_bucket=o.bucket AND d.storage_key=o.object_key)
 AND NOT EXISTS(SELECT 1 FROM assistance_prepared_documents d WHERE d.storage_bucket=o.bucket AND d.storage_key=o.object_key AND d.applied_at IS NULL)
 ORDER BY o.created_at,o.bucket,o.object_key FOR UPDATE OF o SKIP LOCKED LIMIT 1`).Scan(&bucket, &key)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	cleaned := err == nil
	if cleaned {
		if w.storage == nil {
			return false, storage.ErrUnavailable
		}
		if err = w.storage.Delete(ctx, bucket, key); err != nil {
			return false, err
		}
		if _, err = tx.Exec(ctx, `UPDATE document_objects SET deleted_at=now() WHERE bucket=$1 AND object_key=$2`, bucket, key); err != nil {
			return false, err
		}
	}
	// Empty drafts can finish cleanup too. Unmigrated legacy objects deliberately
	// keep their jobs pending; the old volume is never removed by this worker.
	result, err := tx.Exec(ctx, `UPDATE deleted_drafts d SET documents_cleaned_at=now() WHERE d.documents_cleaned_at IS NULL AND NOT EXISTS(SELECT 1 FROM document_objects o WHERE o.application_id=d.application_id AND o.deleted_at IS NULL)`)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return cleaned || result.RowsAffected() > 0, nil
}
