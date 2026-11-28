-- +goose Up
-- Historical coins remain queryable; the superseded award programme is frozen.
DROP TRIGGER assistance_projected_coins ON assistance_requests;
CREATE OR REPLACE FUNCTION record_agent_coins(subject uuid) RETURNS void LANGUAGE sql AS 'SELECT NULL::void';
CREATE TABLE settlement_partners (id uuid PRIMARY KEY, legal_name text NOT NULL);
CREATE TABLE settlement_members (partner_id uuid REFERENCES settlement_partners(id), agent_id uuid NOT NULL, role text NOT NULL CHECK(role IN ('MEMBER','MANAGER')), active boolean NOT NULL DEFAULT true, PRIMARY KEY(partner_id,agent_id));
CREATE UNIQUE INDEX settlement_active_member ON settlement_members(agent_id) WHERE active;
CREATE TABLE settlement_attributions (
 application_id uuid PRIMARY KEY, case_id uuid NOT NULL UNIQUE, partner_id uuid NOT NULL REFERENCES settlement_partners(id), originating_agent_id uuid NOT NULL,
 fixed_at timestamptz NOT NULL, tariff jsonb NOT NULL, funded bigint NOT NULL DEFAULT 0 CHECK(funded>=0), percent_total bigint NOT NULL DEFAULT 0, bonus_total bigint NOT NULL DEFAULT 0,
 expected_funding bigint NOT NULL DEFAULT 0 CHECK(expected_funding>=0));
CREATE TABLE settlement_qualifications(application_id uuid PRIMARY KEY, borrower_key text NOT NULL, eligible boolean NOT NULL, fixed_at timestamptz NOT NULL);
CREATE UNIQUE INDEX settlement_bonus_owner ON settlement_qualifications(borrower_key) WHERE eligible;
CREATE TABLE settlement_financed_companies(partner_id uuid NOT NULL REFERENCES settlement_partners(id), borrower_key text NOT NULL, first_financed_on date NOT NULL, PRIMARY KEY(partner_id,borrower_key));
CREATE TABLE settlement_postings (
 sequence bigserial UNIQUE, posting_id uuid PRIMARY KEY, application_id uuid NOT NULL, loan_id uuid NOT NULL, amount bigint NOT NULL CHECK(amount>0),
 original_posting_id uuid, business_date date NOT NULL, reason text NOT NULL DEFAULT '', processed boolean NOT NULL DEFAULT false);
CREATE TABLE settlement_entries(id uuid PRIMARY KEY, partner_id uuid NOT NULL REFERENCES settlement_partners(id), application_id uuid NOT NULL REFERENCES settlement_attributions(application_id), case_id uuid NOT NULL,
 posting_id uuid, component text NOT NULL, amount bigint NOT NULL, business_date date NOT NULL, recorded_at timestamptz NOT NULL DEFAULT now(), statement_id uuid, payload jsonb NOT NULL,
 UNIQUE(posting_id,component));
CREATE INDEX settlement_entries_partner ON settlement_entries(partner_id,business_date,id);
CREATE TABLE settlement_statements(id uuid PRIMARY KEY, partner_id uuid NOT NULL REFERENCES settlement_partners(id), period text NOT NULL CHECK(period ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'), payload jsonb NOT NULL, UNIQUE(partner_id,period));
CREATE TABLE settlement_payouts(id uuid PRIMARY KEY, statement_id uuid NOT NULL UNIQUE REFERENCES settlement_statements(id), partner_id uuid NOT NULL REFERENCES settlement_partners(id), payload jsonb NOT NULL);
CREATE TABLE settlement_commands(actor_id uuid NOT NULL, command_key uuid NOT NULL, fingerprint text NOT NULL, status integer NOT NULL, etag text NOT NULL, response jsonb NOT NULL, PRIMARY KEY(actor_id,command_key));
CREATE TABLE settlement_events(event_id text PRIMARY KEY, payload_hash bytea NOT NULL);
CREATE TABLE partner_event_inbox(event_id text PRIMARY KEY,payload_hash bytea NOT NULL,received_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE partner_event_outbox(id bigserial PRIMARY KEY,event_id text UNIQUE NOT NULL,topic text NOT NULL,aggregate_id text NOT NULL,payload bytea NOT NULL,published_at timestamptz,created_at timestamptz NOT NULL DEFAULT now());
-- +goose StatementBegin
CREATE FUNCTION freeze_new_coin_awards() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'historical coin awards are frozen'; END;
$$;
-- +goose StatementEnd
CREATE TRIGGER agent_coin_awards_frozen BEFORE INSERT ON agent_coin_ledger FOR EACH ROW EXECUTE FUNCTION freeze_new_coin_awards();
-- +goose Down
DROP TRIGGER agent_coin_awards_frozen ON agent_coin_ledger;
DROP FUNCTION freeze_new_coin_awards();
DROP TABLE partner_event_outbox,partner_event_inbox,settlement_events,settlement_commands,settlement_payouts,settlement_statements,settlement_entries,settlement_postings,settlement_financed_companies,settlement_qualifications,settlement_attributions,settlement_members,settlement_partners;
-- Restore the trigger shape for rollback of older migrations. Its award function
-- remains a no-op: an operational rollback cannot restart the retired programme.
CREATE TRIGGER assistance_projected_coins AFTER INSERT OR UPDATE OF milestones ON assistance_requests
FOR EACH ROW WHEN (NEW.milestones <> '[]'::jsonb) EXECUTE FUNCTION record_projected_agent_coins();
