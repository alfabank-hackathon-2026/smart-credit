-- +goose Up
CREATE TABLE document_reply_evidence (
    reply_id uuid NOT NULL REFERENCES application_documents (id) ON DELETE CASCADE,
    reply_sha256 text NOT NULL,
    baseline_id uuid NOT NULL REFERENCES application_documents (id) ON DELETE CASCADE,
    baseline_sha256 text NOT NULL,
    request_id uuid NOT NULL REFERENCES info_requests (id) ON DELETE CASCADE,
    PRIMARY KEY (reply_id, baseline_id, request_id),
    CHECK (reply_id <> baseline_id)
);

-- A previous writer may send a response during a rolling upgrade. Recover it from
-- the committed event independently of the original file-access backfill.
CREATE TABLE document_reply_backfill (
    event_id uuid PRIMARY KEY REFERENCES outbox (event_id) ON DELETE CASCADE,
    application_id uuid NOT NULL
);
CREATE INDEX document_reply_backfill_application ON document_reply_backfill(application_id);
-- +goose StatementBegin
CREATE FUNCTION queue_document_reply_backfill() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO document_reply_backfill (event_id, application_id) VALUES (NEW.event_id, NEW.aggregate_id);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER queue_document_reply_backfill AFTER INSERT ON outbox
FOR EACH ROW WHEN (NEW.event_type = 'InfoProvided') EXECUTE FUNCTION queue_document_reply_backfill();
INSERT INTO document_reply_backfill SELECT event_id, aggregate_id FROM outbox WHERE event_type='InfoProvided';

-- +goose Down
DROP TRIGGER queue_document_reply_backfill ON outbox;
DROP FUNCTION queue_document_reply_backfill();
DROP TABLE document_reply_backfill;
DROP TABLE document_reply_evidence;
