-- +goose Up
ALTER TABLE client_assistances ADD COLUMN event_version bigint NOT NULL DEFAULT 0;
UPDATE client_assistances a SET event_version = GREATEST(a.request_version, COALESCE((
    SELECT max(o.aggregate_version) FROM assistance_outbox o
    WHERE o.aggregate_type = 'ASSISTANCE' AND o.aggregate_id = a.id
), 0));

CREATE TABLE client_assignment_states (
    assignment_id uuid PRIMARY KEY,
    assistance_id uuid NOT NULL REFERENCES client_assistances(id),
    version bigint NOT NULL CHECK (version > 0),
    offered_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    snapshot jsonb NOT NULL
);
CREATE INDEX client_assignment_latest ON client_assignment_states(assistance_id, offered_at DESC, assignment_id DESC);
CREATE TABLE client_agent_processed_events (
    event_id uuid PRIMARY KEY,
    assignment_id uuid NOT NULL,
    version bigint NOT NULL,
    payload_hash bytea NOT NULL,
    UNIQUE (assignment_id, version)
);

-- +goose Down
DROP TABLE client_agent_processed_events;
DROP TABLE client_assignment_states;
ALTER TABLE client_assistances DROP COLUMN event_version;
