-- +goose Up
CREATE TABLE borrower_mandates (
    org_id uuid NOT NULL,
    user_id uuid NOT NULL,
    revoked_at timestamptz,
    PRIMARY KEY (org_id, user_id)
);
-- Named synthetic representatives from auth devseed. A later employee of the
-- same company needs a separate mandate. Membership alone grants no authority.
INSERT INTO borrower_mandates(org_id,user_id)
SELECT ('20000000-0000-4000-8000-' || lpad(n::text,12,'0'))::uuid,
       ('30000000-0000-4000-8000-' || lpad(n::text,12,'0'))::uuid
FROM (SELECT generate_series(1,9) AS n UNION ALL SELECT generate_series(101,112)) AS demo;

CREATE TABLE partner_applications (
    application_id uuid PRIMARY KEY REFERENCES applications(id),
    case_id uuid NOT NULL UNIQUE,
    invitation_id uuid NOT NULL UNIQUE,
    org_id uuid NOT NULL,
    partner_id uuid NOT NULL,
    originator_id uuid NOT NULL,
    fixed_at timestamptz NOT NULL,
    dossier_version bigint NOT NULL CHECK (dossier_version > 0),
    assistance_id uuid NOT NULL UNIQUE REFERENCES client_assistances(id),
    access_revision bigint NOT NULL DEFAULT 0,
    direct_items text[] NOT NULL,
    allowed_items text[] NOT NULL
);
CREATE TABLE partner_collection_tasks (
    application_id uuid NOT NULL REFERENCES partner_applications(application_id),
    requirement_id text NOT NULL,
    selector jsonb NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    version bigint NOT NULL CHECK (version > 0),
    delegated_agent uuid,
    answered boolean NOT NULL DEFAULT false,
    PRIMARY KEY(application_id, requirement_id)
);
-- Explicit membership in the bank handoff, independent of draft submission.
CREATE TABLE partner_delivered_documents (
    application_id uuid NOT NULL REFERENCES partner_applications(application_id),
    document_id uuid PRIMARY KEY REFERENCES application_documents(id),
    requirement_id text,
    request_revision bigint
);
CREATE TABLE partner_link_failures (
    invitation_id uuid PRIMARY KEY,
    reason_code text NOT NULL
);

COMMENT ON TABLE borrower_mandates IS 'Bank-verified representatives who may act for a borrower organization.';
COMMENT ON TABLE partner_applications IS 'Confirmed links between agency cases and borrower applications.';
COMMENT ON TABLE partner_collection_tasks IS 'Versioned collection requests, recipients, permissions and responses.';
COMMENT ON TABLE partner_delivered_documents IS 'Application documents released to the bank by a confirmed handoff or collection answer.';
COMMENT ON TABLE partner_link_failures IS 'Terminal handoff failures recorded for idempotent retries.';

-- +goose Down
DROP TABLE partner_link_failures;
DROP TABLE partner_delivered_documents;
DROP TABLE partner_collection_tasks;
DROP TABLE partner_applications;
DROP TABLE borrower_mandates;
