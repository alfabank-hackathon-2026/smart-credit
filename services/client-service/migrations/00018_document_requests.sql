-- +goose Up
-- A real application does not exist yet when collecting documents for a need.
ALTER TABLE document_objects ALTER COLUMN application_id DROP NOT NULL;
ALTER TABLE document_objects ADD COLUMN assistance_id uuid REFERENCES client_assistances(id);
ALTER TABLE assistance_prepared_documents ALTER COLUMN application_id DROP NOT NULL;
CREATE TABLE assistance_document_requests (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 snapshot jsonb NOT NULL
);
CREATE INDEX assistance_document_request_list ON assistance_document_requests(assistance_id,created_at,id);
ALTER TABLE assistance_prepared_documents ADD COLUMN request_id uuid REFERENCES assistance_document_requests(id);
ALTER TABLE assistance_prepared_documents ADD COLUMN item_id uuid;
ALTER TABLE assistance_prepared_documents ADD COLUMN review_status text CHECK(review_status IN ('UPLOADED','ACCEPTED','REJECTED'));
ALTER TABLE assistance_prepared_documents ADD COLUMN uploaded_by uuid;
ALTER TABLE assistance_prepared_documents ADD COLUMN bank_transferred_at timestamptz;
ALTER TABLE assistance_prepared_documents ADD CONSTRAINT requested_document_item CHECK (
 (request_id IS NULL AND item_id IS NULL AND review_status IS NULL) OR
 (request_id IS NOT NULL AND item_id IS NOT NULL AND review_status IS NOT NULL AND uploaded_by IS NOT NULL)
);
COMMENT ON TABLE assistance_document_requests IS 'Запросы агента клиенту, требования, решения и неизменяемые ID версий файлов. Это не запросы банка.';
COMMENT ON TABLE assistance_prepared_documents IS 'Исходные файлы агента и ответы клиента на запросы документов до применения пакета; временное хранение 24 часа. Применённые версии сохраняют связь с оригиналом и подтверждённой передачей в банк.';

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM assistance_document_requests) OR
    EXISTS(SELECT 1 FROM document_objects WHERE application_id IS NULL) OR
    EXISTS(SELECT 1 FROM assistance_prepared_documents WHERE application_id IS NULL) THEN
  RAISE EXCEPTION 'Cannot discard document request history or pre-application documents';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE assistance_prepared_documents DROP CONSTRAINT requested_document_item;
ALTER TABLE assistance_prepared_documents DROP COLUMN request_id, DROP COLUMN item_id, DROP COLUMN review_status, DROP COLUMN uploaded_by, DROP COLUMN bank_transferred_at;
DROP TABLE assistance_document_requests;
COMMENT ON TABLE assistance_prepared_documents IS 'Временные документы агента до подтверждения клиентом; срок хранения 24 часа.';
ALTER TABLE assistance_prepared_documents ALTER COLUMN application_id SET NOT NULL;
ALTER TABLE document_objects DROP COLUMN assistance_id;
ALTER TABLE document_objects ALTER COLUMN application_id SET NOT NULL;
