// Package documentcleanup removes document objects from object storage after
// a draft is deleted or after an upload compensation failed. The queue lives
// in Postgres, so deletion survives provider outages and retries are safe:
// S3 DeleteObject is idempotent.
package documentcleanup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const (
	baseBackoff = 30 * time.Second
	maxBackoff  = time.Hour
)

type Worker struct {
	db    *pgxpool.Pool
	store storage.Store
}

func New(db *pgxpool.Pool, store storage.Store) *Worker {
	return &Worker{db: db, store: store}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		cleaned, err := telemetry.Work(ctx, logger, "documentcleanup", w.CleanOne)
		if err == nil && cleaned {
			continue
		}
		if err != nil {
			logger.WarnContext(ctx, "document cleanup failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// CleanOne processes at most one due job. It returns true when a job or a
// draft tombstone changed state, so the loop drains the queue without waiting.
func (w *Worker) CleanOne(ctx context.Context) (bool, error) {
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var jobID, applicationID uuid.UUID
	var bucket, objectKey string
	var attempts int
	err = tx.QueryRow(ctx, `
		SELECT id, application_id, bucket, object_key, attempts
		FROM document_delete_jobs
		WHERE completed_at IS NULL AND next_attempt_at <= now()
		ORDER BY next_attempt_at, created_at
		FOR UPDATE SKIP LOCKED
		LIMIT 1`).Scan(&jobID, &applicationID, &bucket, &objectKey, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		cleaned, finalizeErr := finalizeDrafts(ctx, tx)
		if finalizeErr != nil {
			return false, finalizeErr
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return cleaned, nil
	}
	if err != nil {
		return false, fmt.Errorf("reserve document deletion job: %w", err)
	}

	deleteErr := w.store.Delete(ctx, storage.Ref{Bucket: bucket, Key: objectKey})
	if deleteErr == nil || errors.Is(deleteErr, storage.ErrNotFound) {
		if _, err := tx.Exec(ctx, `
			UPDATE document_delete_jobs
			SET attempts = attempts + 1, completed_at = now(), last_error = NULL
			WHERE id = $1`, jobID); err != nil {
			return false, fmt.Errorf("complete document deletion job: %w", err)
		}
	} else {
		backoff := retryDelay(attempts)
		if _, err := tx.Exec(ctx, `
			UPDATE document_delete_jobs
			SET attempts = attempts + 1, next_attempt_at = now() + $2::interval, last_error = $3
			WHERE id = $1`, jobID, backoff.String(), truncate(deleteErr.Error(), 500)); err != nil {
			return false, fmt.Errorf("reschedule document deletion job: %w", err)
		}
	}

	if _, err := finalizeDrafts(ctx, tx); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// finalizeDrafts closes tombstones only when no pending job references them.
func finalizeDrafts(ctx context.Context, tx pgx.Tx) (bool, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE deleted_drafts d
		SET documents_cleaned_at = now()
		WHERE d.documents_cleaned_at IS NULL
		  AND NOT EXISTS (
		      SELECT 1 FROM document_delete_jobs j
		      WHERE j.application_id = d.application_id AND j.completed_at IS NULL
		  )`)
	if err != nil {
		return false, fmt.Errorf("finalize deleted drafts: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func retryDelay(attempts int) time.Duration {
	delay := time.Duration(float64(baseBackoff) * math.Pow(2, math.Min(float64(attempts), 7)))
	if delay > maxBackoff {
		return maxBackoff
	}
	return delay
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
