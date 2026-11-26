-- +goose Up
-- Document originals move from a local volume to a private S3 bucket.
-- bucket and content_type stay nullable until the one-off migration fills
-- them for pre-existing rows; storage_key keeps its unique constraint and
-- now holds the object key for new uploads.
ALTER TABLE application_documents
    ADD COLUMN bucket text,
    ADD COLUMN content_type text,
    ADD COLUMN upload_state text NOT NULL DEFAULT 'CONFIRMED'
        CHECK (upload_state IN ('CONFIRMED', 'DELETE_PENDING', 'DELETED')),
    ADD COLUMN deleted_at timestamptz,
    ADD CONSTRAINT application_documents_bucket_check CHECK (bucket IS NULL OR btrim(bucket) <> ''),
    ADD CONSTRAINT application_documents_content_type_check CHECK (content_type IS NULL OR btrim(content_type) <> '');

CREATE INDEX application_documents_bucket_key_idx
    ON application_documents (bucket, storage_key);

-- Deletion queue: object keys are captured before metadata rows disappear,
-- so the worker can retry S3 deletes idempotently after a storage outage.
CREATE TABLE document_delete_jobs (
    id uuid PRIMARY KEY,
    application_id uuid NOT NULL,
    document_id uuid,
    bucket text NOT NULL CHECK (btrim(bucket) <> ''),
    object_key text NOT NULL CHECK (btrim(object_key) <> ''),
    reason text NOT NULL CHECK (reason IN ('db_failure', 'draft_deleted', 'orphan')),
    attempts int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error text,
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX document_delete_jobs_due_idx
    ON document_delete_jobs (next_attempt_at)
    WHERE completed_at IS NULL;

CREATE INDEX document_delete_jobs_application_idx
    ON document_delete_jobs (application_id)
    WHERE completed_at IS NULL;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM document_delete_jobs WHERE completed_at IS NULL) THEN
        RAISE EXCEPTION 'Cannot drop pending document deletion jobs';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE document_delete_jobs;
DROP INDEX application_documents_bucket_key_idx;
ALTER TABLE application_documents
    DROP CONSTRAINT application_documents_content_type_check,
    DROP CONSTRAINT application_documents_bucket_check,
    DROP COLUMN deleted_at,
    DROP COLUMN upload_state,
    DROP COLUMN content_type,
    DROP COLUMN bucket;
