-- +goose Up
-- A partner handoff is visible to bank readers before the borrower submits the draft.
-- +goose StatementBegin
CREATE FUNCTION mark_partner_document_transferred() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE application_documents AS d SET bank_transferred_sha256 = o.sha256
    FROM document_objects AS o
    WHERE d.id = NEW.document_id AND d.application_id = NEW.application_id
      AND o.application_id = d.application_id
      AND o.bucket = d.storage_bucket AND o.object_key = d.storage_key
      AND o.sha256 = d.sha256 AND o.size_bytes = d.size_bytes AND o.deleted_at IS NULL
      AND (d.bank_transferred_sha256 IS NULL OR d.bank_transferred_sha256 = o.sha256);
    IF NOT FOUND THEN
        RAISE EXCEPTION 'Partner document does not match the transferred object';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mark_partner_document_transferred AFTER INSERT ON partner_delivered_documents
FOR EACH ROW EXECUTE FUNCTION mark_partner_document_transferred();

-- Install the trigger first to serialize this backfill with concurrent deliveries.
UPDATE application_documents AS d
SET bank_transferred_sha256 = o.sha256
FROM partner_delivered_documents AS p
JOIN document_objects AS o ON o.application_id = p.application_id
WHERE d.id = p.document_id AND d.application_id = p.application_id
  AND d.bank_transferred_sha256 IS NULL
  AND o.bucket = d.storage_bucket AND o.object_key = d.storage_key
  AND o.sha256 = d.sha256 AND o.size_bytes = d.size_bytes AND o.deleted_at IS NULL;

-- +goose Down
-- Historical delivery markers also serve ordinary submissions and must persist.
DROP TRIGGER mark_partner_document_transferred ON partner_delivered_documents;
DROP FUNCTION mark_partner_document_transferred();
