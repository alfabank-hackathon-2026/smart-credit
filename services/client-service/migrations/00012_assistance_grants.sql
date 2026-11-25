-- +goose Up
-- Adopt the same table on development databases that ran the former version 11.
CREATE TABLE IF NOT EXISTS client_assistance_grants (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    assistance_id uuid NOT NULL REFERENCES client_assistances (id),
    assignment_id uuid NOT NULL UNIQUE CHECK (assignment_id <> '00000000-0000-0000-0000-000000000000'),
    agent_id uuid NOT NULL CHECK (agent_id <> '00000000-0000-0000-0000-000000000000'),
    org_id uuid NOT NULL,
    need_id uuid NOT NULL,
    application_id uuid CHECK (application_id <> '00000000-0000-0000-0000-000000000000'),
    activated_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz CHECK (revoked_at >= activated_at),
    FOREIGN KEY (org_id, need_id) REFERENCES credit_needs (org_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS client_assistance_one_active_grant
    ON client_assistance_grants (assistance_id) WHERE revoked_at IS NULL;

-- +goose Down
DROP TABLE client_assistance_grants;
