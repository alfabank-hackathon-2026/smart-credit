-- +goose Up
-- Small generated files use the same PostgreSQL bytea storage as partner_documents.
-- No backfill: documents are created only for new authorised payout requests.
CREATE TABLE settlement_payout_documents (
 id uuid PRIMARY KEY,
 payout_id uuid NOT NULL UNIQUE REFERENCES settlement_payouts(id),
 partner_id uuid NOT NULL REFERENCES settlement_partners(id),
 number text NOT NULL UNIQUE,
 created_at timestamptz NOT NULL,
 snapshot jsonb NOT NULL,
 status text NOT NULL CHECK(status IN ('PENDING','READY','FAILED')),
 content bytea,
 sha256 text,
 CHECK ((status='READY' AND content IS NOT NULL AND octet_length(content) BETWEEN 1 AND 5242880 AND sha256 IS NOT NULL AND sha256 ~ '^[0-9a-f]{64}$') OR
        (status<>'READY' AND content IS NULL AND sha256 IS NULL))
);
CREATE INDEX settlement_payout_documents_history ON settlement_payout_documents(partner_id,id);
COMMENT ON TABLE settlement_payout_documents IS 'Immutable demo payout request snapshots and regenerable PDFs. Never evidence of payment.';
-- +goose StatementBegin
CREATE FUNCTION freeze_payout_document() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF ROW(NEW.id,NEW.payout_id,NEW.partner_id,NEW.number,NEW.created_at,NEW.snapshot)
    IS DISTINCT FROM ROW(OLD.id,OLD.payout_id,OLD.partner_id,OLD.number,OLD.created_at,OLD.snapshot)
    OR OLD.status='READY' AND ROW(NEW.status,NEW.content,NEW.sha256) IS DISTINCT FROM ROW(OLD.status,OLD.content,OLD.sha256) THEN
  RAISE EXCEPTION 'payout document is immutable';
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER settlement_payout_document_immutable BEFORE UPDATE ON settlement_payout_documents FOR EACH ROW EXECUTE FUNCTION freeze_payout_document();
-- +goose Down
DROP TABLE settlement_payout_documents;
DROP FUNCTION freeze_payout_document();
