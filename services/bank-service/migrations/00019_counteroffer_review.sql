-- +goose Up
ALTER TABLE cases DROP CONSTRAINT cases_status_check;
ALTER TABLE cases ADD CONSTRAINT cases_status_check CHECK (status IN (
 'SUBMITTED','VALIDATION','NEEDS_INFO','ENRICHMENT','SCORING','DECISION','MANUAL_REVIEW',
 'OFFER','COUNTER_OFFER','AGENT_NEGOTIATION','OFFER_ACCEPTED','SIGNING','DISBURSED','REJECTED','CANCELLED','EXPIRED'));
ALTER TABLE offers DROP CONSTRAINT offers_status_check;
ALTER TABLE offers ADD CONSTRAINT offers_status_check CHECK (status IN ('AVAILABLE','NEGOTIATION','ACCEPTED','DECLINED','EXPIRED','SIGNED'));
ALTER TABLE offers ADD COLUMN source_negotiation_id uuid;
ALTER TABLE offers ADD COLUMN source_proposal_version bigint;
ALTER TABLE offers ADD COLUMN source_decision_id uuid;
ALTER TABLE offers ADD CONSTRAINT offers_counteroffer_source_check CHECK (
 (source_negotiation_id IS NULL AND source_proposal_version IS NULL AND source_decision_id IS NULL) OR
 (kind='OFFER' AND source_negotiation_id IS NOT NULL AND source_proposal_version>0 AND source_decision_id IS NOT NULL));
CREATE UNIQUE INDEX offers_counteroffer_final_idx ON offers(source_negotiation_id,source_proposal_version)
 WHERE source_negotiation_id IS NOT NULL;
CREATE TABLE bank_counteroffer_reviews (
 application_id uuid PRIMARY KEY REFERENCES cases(id),
 negotiation_id uuid NOT NULL UNIQUE,
 version bigint NOT NULL CHECK(version>0),
 snapshot bytea NOT NULL
);
CREATE TABLE bank_counteroffer_revisions (
 negotiation_id uuid NOT NULL REFERENCES bank_counteroffer_reviews(negotiation_id),
 proposal_version bigint NOT NULL CHECK(proposal_version>0),
 bank_offer_id uuid NOT NULL UNIQUE REFERENCES offers(id),
 snapshot bytea NOT NULL,
 assessment_generation bigint NOT NULL,
 input_revision bigint NOT NULL,
 PRIMARY KEY(negotiation_id,proposal_version)
);
-- Revision terms and bank approval provenance cannot be rewritten, even by a later status transition.
-- +goose StatementBegin
CREATE FUNCTION bank_counteroffer_revision_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'counteroffer revision is immutable'; END $$;
-- +goose StatementEnd
CREATE TRIGGER bank_counteroffer_revision_immutable BEFORE UPDATE OR DELETE ON bank_counteroffer_revisions
 FOR EACH ROW EXECUTE FUNCTION bank_counteroffer_revision_immutable();
CREATE TABLE bank_counteroffer_commands (
 decision_id uuid PRIMARY KEY,
 application_id uuid NOT NULL REFERENCES cases(id),
 command_hash bytea NOT NULL CHECK(octet_length(command_hash)=32),
 command bytea NOT NULL,
 result bytea NOT NULL
);
CREATE TABLE bank_counteroffer_inbox (
 event_id uuid PRIMARY KEY,
 application_id uuid NOT NULL REFERENCES cases(id),
 topic text NOT NULL,
 aggregate_version bigint NOT NULL CHECK(aggregate_version>0),
 payload_hash bytea NOT NULL CHECK(octet_length(payload_hash)=32),
 UNIQUE(application_id,topic,aggregate_version)
);
COMMENT ON TABLE bank_counteroffer_reviews IS 'Bank review snapshot; route is a client-owned projection and has its own version.';
COMMENT ON TABLE bank_counteroffer_revisions IS 'Immutable bank-approved terms and assessment provenance. No borrower acceptance.';
COMMENT ON TABLE bank_counteroffer_commands IS 'Durable terminal results for authorized client-service commands, including stale conflicts.';
COMMENT ON TABLE bank_counteroffer_inbox IS 'Transactional event identity and payload protection for counteroffer delivery.';

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM bank_counteroffer_reviews) THEN
 RAISE EXCEPTION 'Cannot remove persisted counteroffer history; restore a reviewed backup'; END IF;
END $$;
-- +goose StatementEnd
DROP TABLE bank_counteroffer_inbox,bank_counteroffer_commands,bank_counteroffer_revisions,bank_counteroffer_reviews;
DROP FUNCTION bank_counteroffer_revision_immutable();
ALTER TABLE offers DROP CONSTRAINT offers_counteroffer_source_check;
DROP INDEX offers_counteroffer_final_idx;
ALTER TABLE offers DROP COLUMN source_negotiation_id,DROP COLUMN source_proposal_version,DROP COLUMN source_decision_id;
ALTER TABLE offers DROP CONSTRAINT offers_status_check;
ALTER TABLE offers ADD CONSTRAINT offers_status_check CHECK(status IN('AVAILABLE','ACCEPTED','DECLINED','EXPIRED','SIGNED'));
ALTER TABLE cases DROP CONSTRAINT cases_status_check;
ALTER TABLE cases ADD CONSTRAINT cases_status_check CHECK(status IN('SUBMITTED','VALIDATION','NEEDS_INFO','ENRICHMENT','SCORING','DECISION','MANUAL_REVIEW','OFFER','COUNTER_OFFER','OFFER_ACCEPTED','SIGNING','DISBURSED','REJECTED','CANCELLED','EXPIRED'));
