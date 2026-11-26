package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
)

const statusDraft = "DRAFT"

func (r *Repository) Delete(ctx context.Context, params model.DeleteApplicationParams) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin draft deletion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var status string
	var version, eventVersion int64
	err = tx.QueryRow(ctx, `SELECT status, version, client_event_version FROM applications
 WHERE id=$1 AND org_id=$2 FOR UPDATE`, params.ApplicationID, params.OrgID).Scan(&status, &version, &eventVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrApplicationNotFound
	}
	if err != nil {
		return fmt.Errorf("lock draft for deletion: %w", err)
	}
	if status != statusDraft || eventVersion != 0 {
		return domain.ErrApplicationNotDraft
	}
	if version != params.ExpectedVersion {
		return domain.ErrApplicationVersionConflict
	}
	if err = assistance.CloseDraft(ctx, tx, params.OrgID, params.ApplicationID); err != nil {
		return fmt.Errorf("close draft assistance: %w", err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO deleted_drafts(application_id, org_id) VALUES ($1,$2)`, params.ApplicationID, params.OrgID); err != nil {
		return fmt.Errorf("record draft deletion: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE application_id=$1 AND route<>$2`, params.ApplicationID, idempotencyRoute); err != nil {
		return fmt.Errorf("delete draft action keys: %w", err)
	}
	if _, err = tx.Exec(ctx, `UPDATE idempotency_keys SET application_id=NULL, response_status=410, response_body='{}'::jsonb, response_headers='{}'::jsonb WHERE application_id=$1`, params.ApplicationID); err != nil {
		return fmt.Errorf("tombstone draft creation keys: %w", err)
	}
	// Capture object keys before the metadata rows disappear: the worker can
	// then delete S3 objects idempotently, even if the storage is down now.
	if _, err = tx.Exec(ctx, `
		INSERT INTO document_delete_jobs (id, application_id, document_id, bucket, object_key, reason)
		SELECT gen_random_uuid(), application_id, id, bucket, storage_key, 'draft_deleted'
		FROM application_documents
		WHERE application_id = $1 AND bucket IS NOT NULL`, params.ApplicationID); err != nil {
		return fmt.Errorf("queue draft document deletion: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM application_documents WHERE application_id=$1`, params.ApplicationID); err != nil {
		return fmt.Errorf("delete draft document metadata: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM timeline_entries WHERE application_id=$1`, params.ApplicationID); err != nil {
		return fmt.Errorf("delete draft timeline: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM applications WHERE id=$1 AND org_id=$2`, params.ApplicationID, params.OrgID); err != nil {
		return fmt.Errorf("delete draft: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit draft deletion: %w", err)
	}
	return nil
}
