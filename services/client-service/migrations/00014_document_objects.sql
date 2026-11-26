-- +goose Up
ALTER TABLE application_documents ADD COLUMN storage_bucket text NOT NULL DEFAULT '';
ALTER TABLE application_documents ADD COLUMN content_type text NOT NULL DEFAULT 'application/octet-stream';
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
SELECT '', storage_key, application_id, size_bytes, sha256, 'application/octet-stream' FROM application_documents;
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
