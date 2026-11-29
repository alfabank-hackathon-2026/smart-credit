-- +goose Up
CREATE TABLE client_session_links (
    id uuid PRIMARY KEY,
    application_id uuid NOT NULL UNIQUE REFERENCES applications(id),
    org_id uuid NOT NULL,
    user_id uuid NOT NULL,
    representation_id uuid NOT NULL REFERENCES agent_representations(id),
    assistance_id uuid NOT NULL REFERENCES client_assistances(id),
    partner_id uuid NOT NULL,
    case_id uuid NOT NULL,
    issued_by uuid NOT NULL,
    grant_id uuid NOT NULL REFERENCES client_assistance_grants(id),
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    FOREIGN KEY (org_id, user_id) REFERENCES borrower_mandates(org_id, user_id),
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '24 hours')
);
COMMENT ON TABLE client_session_links IS 'Short-lived bearer links issued by an authorized agency employee for the exact bank-verified borrower representative; only token hashes are stored.';

-- +goose Down
DROP TABLE client_session_links;
