-- +goose Up
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_actor_type_check;
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_check;
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_actor_type_check CHECK(actor_type IN ('SYSTEM','CLIENT','AGENT'));
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_check CHECK((actor_type='SYSTEM' AND actor_id IS NULL) OR (actor_type IN ('CLIENT','AGENT') AND actor_id IS NOT NULL));
CREATE TABLE agent_representations (
 id uuid PRIMARY KEY,
 org_id uuid NOT NULL,
 representative_user_id uuid NOT NULL,
 partner_id uuid NOT NULL,
 case_id uuid,
 evidence_pdf bytea NOT NULL CHECK(octet_length(evidence_pdf)>0),
 evidence_sha256 text NOT NULL CHECK(length(evidence_sha256)=64),
 evidence_reference text NOT NULL CHECK(length(evidence_reference)>0),
 allowed_items text[] NOT NULL,
 verified_by uuid NOT NULL,
 verified_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 revoked_at timestamptz,
 CHECK(expires_at>verified_at),
 FOREIGN KEY(org_id,representative_user_id) REFERENCES borrower_mandates(org_id,user_id)
);
ALTER TABLE client_assistances ADD COLUMN representation_id uuid REFERENCES agent_representations(id);
ALTER TABLE partner_applications ADD COLUMN representation_id uuid REFERENCES agent_representations(id);
ALTER TABLE partner_collection_tasks DROP CONSTRAINT partner_collection_tasks_application_id_fkey;
ALTER TABLE partner_collection_tasks ADD CONSTRAINT partner_collection_tasks_application_id_fkey FOREIGN KEY(application_id) REFERENCES applications(id);
ALTER TABLE partner_collection_tasks ADD COLUMN privacy_revoked boolean NOT NULL DEFAULT false;
ALTER TABLE partner_collection_tasks ADD COLUMN bank_request_id uuid;
ALTER TABLE partner_collection_tasks ADD COLUMN answer_json jsonb;
COMMENT ON TABLE agent_representations IS 'Documented agency authority verified by bank staff; never inferred from legacy assistance consent.';
-- +goose Down
-- Historical AGENT audit entries must not be relabelled as CLIENT on rollback.
-- PostgreSQL refuses the rollback if such entries already exist.
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_check;
ALTER TABLE timeline_entries DROP CONSTRAINT timeline_entries_actor_type_check;
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_actor_type_check CHECK(actor_type IN ('SYSTEM','CLIENT'));
ALTER TABLE timeline_entries ADD CONSTRAINT timeline_entries_check CHECK((actor_type='SYSTEM' AND actor_id IS NULL) OR (actor_type='CLIENT' AND actor_id IS NOT NULL));
ALTER TABLE partner_collection_tasks DROP COLUMN privacy_revoked;
ALTER TABLE partner_collection_tasks DROP COLUMN answer_json;
ALTER TABLE partner_collection_tasks DROP COLUMN bank_request_id;
ALTER TABLE partner_applications DROP COLUMN representation_id;
ALTER TABLE client_assistances DROP COLUMN representation_id;
DROP TABLE agent_representations;
