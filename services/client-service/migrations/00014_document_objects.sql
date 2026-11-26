-- +goose Up
-- Some older demo volumes already store a nullable MIME type. Preserve the original column on downgrade.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'application_documents'::regclass
               AND attname = 'content_type' AND NOT attisdropped) THEN
        ALTER TABLE application_documents RENAME COLUMN content_type TO legacy_content_type;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE application_documents ADD COLUMN storage_bucket text NOT NULL DEFAULT '';
ALTER TABLE application_documents ADD COLUMN content_type text NOT NULL DEFAULT 'application/octet-stream';
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'application_documents'::regclass
               AND attname = 'legacy_content_type' AND NOT attisdropped) THEN
        UPDATE application_documents d
        SET content_type = coalesce(legacy_content_type, 'application/octet-stream'),
            storage_bucket = coalesce(to_jsonb(d)->>'bucket', '');
    END IF;
END $$;
-- +goose StatementEnd
CREATE TABLE document_objects (
    bucket text NOT NULL,
    object_key text NOT NULL,
    application_id uuid NOT NULL,
    size_bytes bigint NOT NULL,
    sha256 text NOT NULL,
    content_type text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    delete_requested_at timestamptz,
    deleted_at timestamptz,
    PRIMARY KEY (bucket, object_key)
);
-- Legacy originals remain on the volume until the explicit verified migration.
INSERT INTO document_objects(bucket, object_key, application_id, size_bytes, sha256, content_type)
SELECT storage_bucket, storage_key, application_id, size_bytes, sha256, content_type FROM application_documents;
CREATE INDEX document_objects_cleanup ON document_objects(created_at) WHERE deleted_at IS NULL;

COMMENT ON TABLE document_objects IS 'Реестр объектов S3 и надёжная очередь очистки документов.';

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM document_objects WHERE bucket <> '') THEN
        RAISE EXCEPTION 'Cannot discard S3 object metadata';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE document_objects;
ALTER TABLE application_documents DROP COLUMN content_type, DROP COLUMN storage_bucket;
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'application_documents'::regclass
               AND attname = 'legacy_content_type' AND NOT attisdropped) THEN
        ALTER TABLE application_documents RENAME COLUMN legacy_content_type TO content_type;
    END IF;
END $$;
-- +goose StatementEnd
