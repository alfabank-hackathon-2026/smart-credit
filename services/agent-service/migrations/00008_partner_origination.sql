-- +goose Up
ALTER TABLE settlement_members ADD COLUMN display_name text;
CREATE VIEW active_partner_members AS
 SELECT m.partner_id, m.agent_id, COALESCE(m.display_name, m.agent_id::text) AS display_name, m.role
 FROM settlement_members m
 WHERE m.active AND NOT EXISTS (SELECT 1 FROM agents a WHERE a.id=m.agent_id AND NOT a.is_active);
CREATE TABLE partner_prospects (
 id uuid PRIMARY KEY,
 partner_id uuid NOT NULL REFERENCES settlement_partners(id),
 inn text NOT NULL CHECK (inn ~ '^[0-9]{10}([0-9]{2})?$'),
 details jsonb NOT NULL,
 version bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(partner_id,inn),
 UNIQUE(partner_id,id)
);
CREATE TABLE partner_cases (
 id uuid PRIMARY KEY,
 partner_id uuid NOT NULL REFERENCES settlement_partners(id),
 prospect_id uuid NOT NULL,
 originator uuid NOT NULL,
 assignee uuid,
 status text NOT NULL CHECK(status IN ('AVAILABLE','IN_PROGRESS','AWAITING_CLIENT','LINKING','LINKED','CLOSED')),
 version bigint NOT NULL DEFAULT 1,
 dossier_version bigint NOT NULL DEFAULT 1,
 draft jsonb NOT NULL DEFAULT '{}',
 collection_options jsonb NOT NULL DEFAULT '[]',
 invitation_id uuid,
 link jsonb,
 access_revision bigint NOT NULL DEFAULT 0,
 grant_id uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(partner_id,prospect_id) REFERENCES partner_prospects(partner_id,id),
 FOREIGN KEY(partner_id,originator) REFERENCES settlement_members(partner_id,agent_id),
 FOREIGN KEY(partner_id,assignee) REFERENCES settlement_members(partner_id,agent_id)
);
CREATE INDEX partner_cases_portfolio_idx ON partner_cases(partner_id,id);
CREATE UNIQUE INDEX partner_cases_linked_assistance ON partner_cases((link->>'assistance_id')) WHERE link IS NOT NULL;
CREATE TABLE partner_documents (
 id uuid PRIMARY KEY,
 case_id uuid NOT NULL REFERENCES partner_cases(id),
 metadata jsonb NOT NULL,
 content bytea NOT NULL CHECK(octet_length(content) BETWEEN 1 AND 5242880),
 removed boolean NOT NULL DEFAULT false
);
CREATE INDEX partner_documents_case_idx ON partner_documents(case_id,id);
CREATE TABLE partner_invitations (
 id uuid PRIMARY KEY,
 case_id uuid NOT NULL REFERENCES partner_cases(id),
 token_hash bytea NOT NULL UNIQUE,
 snapshot jsonb NOT NULL,
 status text NOT NULL,
 version bigint NOT NULL DEFAULT 1,
 expires_at timestamptz NOT NULL,
 org_id uuid,
 user_id uuid,
 assignment_id uuid,
 fixed_at timestamptz,
 tariff jsonb,
 feedback text
);
CREATE UNIQUE INDEX partner_invitations_pending ON partner_invitations(case_id) WHERE status='PENDING';
CREATE TABLE partner_commands (
 actor_id uuid NOT NULL,
 route text NOT NULL,
 key uuid NOT NULL,
 digest bytea NOT NULL,
 status int NOT NULL,
 version bigint NOT NULL,
 result jsonb NOT NULL,
 PRIMARY KEY(actor_id,route,key)
);
COMMENT ON TABLE partner_prospects IS 'Company contacts recorded in a single agency portfolio.';
COMMENT ON TABLE partner_cases IS 'Agency cases, immutable originators and current employee assignments.';
COMMENT ON TABLE partner_documents IS 'Original files and metadata uploaded into an agency dossier.';
COMMENT ON TABLE partner_invitations IS 'Versioned invitation snapshots and verified borrower decisions.';
COMMENT ON TABLE partner_commands IS 'Idempotent agency command results scoped to the authenticated actor.';

-- +goose Down
DROP TABLE partner_commands,partner_invitations,partner_documents,partner_cases,partner_prospects;
DROP VIEW active_partner_members;
ALTER TABLE settlement_members DROP COLUMN display_name;
