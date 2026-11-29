-- +goose Up
ALTER TABLE applications DROP CONSTRAINT applications_status_check;
ALTER TABLE applications ADD CONSTRAINT applications_status_check CHECK (status IN (
 'DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_INFO','OFFER_AVAILABLE','FORMALIZING','DISBURSED','REJECTED','CLOSED','TERMS_NEGOTIATION'));
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_status_check;
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_status_check CHECK (status IN (
 'DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_INFO','OFFER_AVAILABLE','FORMALIZING','DISBURSED','REJECTED','CLOSED','TERMS_NEGOTIATION'));
ALTER TABLE offers ADD COLUMN source_counteroffer jsonb;
CREATE TABLE client_counteroffer_reviews (
 application_id uuid PRIMARY KEY REFERENCES partner_applications(application_id),
 bank_version bigint NOT NULL DEFAULT 0,
 snapshot bytea,
 route bytea,
 route_facts bytea,
 availability bytea,
 availability_failed boolean NOT NULL DEFAULT false,
 bank_transport bigint NOT NULL DEFAULT 0,
 agent_transport bigint NOT NULL DEFAULT 0
);
CREATE TABLE client_counteroffer_inbox (
 event_id uuid PRIMARY KEY,
 application_id uuid NOT NULL REFERENCES partner_applications(application_id),
 topic text NOT NULL,
 transport_version bigint NOT NULL CHECK(transport_version>0),
 payload_hash bytea NOT NULL,
 UNIQUE(application_id,topic,transport_version)
);
CREATE TABLE client_counteroffer_commands (
 case_id uuid NOT NULL REFERENCES partner_applications(case_id),
 actor_id uuid NOT NULL,
 idempotency_key uuid NOT NULL,
 request_hash bytea NOT NULL,
 decision_id uuid NOT NULL UNIQUE,
 receipt bytea NOT NULL,
 PRIMARY KEY(case_id,actor_id,idempotency_key)
);
COMMENT ON TABLE client_counteroffer_reviews IS 'Safe bank snapshots and independent client route and agent availability watermarks.';
COMMENT ON TABLE client_counteroffer_inbox IS 'Transactional event identities and hashes; raw transport payloads are not retained.';
COMMENT ON TABLE client_counteroffer_commands IS 'Durable authorized decisions, replayed only after a live access check.';
-- +goose Down
-- Refuse to erase durable commands or their audit on rollback.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM client_counteroffer_reviews) OR EXISTS(SELECT 1 FROM client_counteroffer_commands) OR EXISTS(SELECT 1 FROM client_counteroffer_inbox) THEN
  RAISE EXCEPTION 'counteroffer review data must be retained before downgrade';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE applications DROP CONSTRAINT applications_status_check;
ALTER TABLE applications ADD CONSTRAINT applications_status_check CHECK (status IN (
 'DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_INFO','OFFER_AVAILABLE','FORMALIZING','DISBURSED','REJECTED','CLOSED'));
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_status_check;
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_status_check CHECK (status IN (
 'DRAFT','SUBMITTED','UNDER_REVIEW','NEEDS_INFO','OFFER_AVAILABLE','FORMALIZING','DISBURSED','REJECTED','CLOSED'));
DROP TABLE client_counteroffer_commands;
DROP TABLE client_counteroffer_inbox;
DROP TABLE client_counteroffer_reviews;
ALTER TABLE offers DROP COLUMN source_counteroffer;
