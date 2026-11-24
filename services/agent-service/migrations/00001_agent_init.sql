-- +goose Up
CREATE TABLE agents (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    is_active boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_slots (
    agent_id uuid NOT NULL REFERENCES agents (id),
    slot_no integer NOT NULL CHECK (slot_no > 0),
    PRIMARY KEY (agent_id, slot_no)
);

CREATE TABLE assistance_requests (
    assistance_id uuid PRIMARY KEY CHECK (assistance_id <> '00000000-0000-0000-0000-000000000000'),
    assistance_request_id uuid NOT NULL UNIQUE CHECK (assistance_request_id <> '00000000-0000-0000-0000-000000000000'),
    org_id uuid NOT NULL CHECK (org_id <> '00000000-0000-0000-0000-000000000000'),
    need_id uuid NOT NULL CHECK (need_id <> '00000000-0000-0000-0000-000000000000'),
    application_id uuid CHECK (application_id <> '00000000-0000-0000-0000-000000000000'),
    request_version bigint NOT NULL CHECK (request_version > 0),
    consent_version bigint NOT NULL CHECK (consent_version > 0),
    client_event_version bigint NOT NULL CHECK (client_event_version > 0),
    lifecycle text NOT NULL CHECK (lifecycle IN ('OPEN', 'CLOSED')),
    created_at timestamptz NOT NULL,
    queued_at timestamptz NOT NULL DEFAULT now(),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    close_reason text CHECK (close_reason IN (
        'CLIENT_CANCELLED', 'DRAFT_DELETED', 'NEED_COMPLETED', 'APPLICATION_TERMINAL'
    )),
    UNIQUE (assistance_id, assistance_request_id, org_id, need_id),
    CHECK ((lifecycle = 'OPEN' AND closed_at IS NULL AND close_reason IS NULL) OR
        (lifecycle = 'CLOSED' AND closed_at IS NOT NULL AND close_reason IS NOT NULL)),
    CHECK (closed_at IS NULL OR closed_at >= created_at)
);

CREATE UNIQUE INDEX assistance_requests_open_need_idx
    ON assistance_requests (org_id, need_id) WHERE lifecycle = 'OPEN';
CREATE UNIQUE INDEX assistance_requests_open_application_idx
    ON assistance_requests (org_id, application_id)
    WHERE lifecycle = 'OPEN' AND application_id IS NOT NULL;
CREATE INDEX assistance_requests_queue_idx
    ON assistance_requests (next_attempt_at, queued_at, assistance_id) WHERE lifecycle = 'OPEN';

CREATE TABLE assignments (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    assistance_id uuid NOT NULL,
    assistance_request_id uuid NOT NULL,
    org_id uuid NOT NULL,
    need_id uuid NOT NULL,

    application_id uuid CHECK (application_id <> '00000000-0000-0000-0000-000000000000'),
    request_version bigint NOT NULL CHECK (request_version > 0),
    agent_id uuid NOT NULL REFERENCES agents (id),
    slot_no integer CHECK (slot_no > 0),
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    status text NOT NULL CHECK (status IN (
        'OFFERED', 'PENDING_ACTIVATION', 'ACTIVE', 'DECLINED', 'EXPIRED',
        'ACTIVATION_REJECTED', 'CLOSED'
    )),
    offered_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    grant_id uuid CHECK (grant_id <> '00000000-0000-0000-0000-000000000000'),
    grant_version bigint CHECK (grant_version > 0),
    reason text CHECK (reason IN (
        'AGENT_DECLINED', 'OFFER_TIMEOUT', 'REQUEST_CLOSED', 'SCOPE_CHANGED',
        'CLIENT_CANCELLED', 'DRAFT_DELETED', 'APPLICATION_TERMINAL'
    )),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (assistance_id, assistance_request_id, org_id, need_id)
        REFERENCES assistance_requests (assistance_id, assistance_request_id, org_id, need_id),
    FOREIGN KEY (agent_id, slot_no) REFERENCES agent_slots (agent_id, slot_no),
    CHECK (expires_at > offered_at),
    CHECK (updated_at >= offered_at),
    CHECK ((status IN ('OFFERED', 'PENDING_ACTIVATION', 'ACTIVE')) = (slot_no IS NOT NULL)),
    CHECK ((grant_id IS NULL) = (grant_version IS NULL)),
    CHECK (status <> 'ACTIVE' OR grant_id IS NOT NULL),
    CHECK (status NOT IN ('OFFERED', 'PENDING_ACTIVATION') OR grant_id IS NULL)
);

CREATE UNIQUE INDEX assignments_occupied_slot_idx
    ON assignments (agent_id, slot_no) WHERE slot_no IS NOT NULL;
CREATE UNIQUE INDEX assignments_live_assistance_idx
    ON assignments (assistance_id) WHERE status IN ('OFFERED', 'PENDING_ACTIVATION', 'ACTIVE');
CREATE UNIQUE INDEX assignments_live_need_idx
    ON assignments (org_id, need_id) WHERE status IN ('OFFERED', 'PENDING_ACTIVATION', 'ACTIVE');
CREATE UNIQUE INDEX assignments_live_application_idx
    ON assignments (org_id, application_id)
    WHERE application_id IS NOT NULL AND status IN ('OFFERED', 'PENDING_ACTIVATION', 'ACTIVE');
CREATE INDEX assignments_agent_page_idx ON assignments (agent_id, offered_at, id);
CREATE INDEX assignments_agent_status_page_idx ON assignments (agent_id, status, offered_at, id);
CREATE INDEX assignments_history_idx ON assignments (assistance_id, offered_at, id);
CREATE INDEX assignments_expiration_idx ON assignments (expires_at, id) WHERE status = 'OFFERED';


CREATE TABLE activation_jobs (
    assignment_id uuid PRIMARY KEY REFERENCES assignments (id),
    idempotency_key uuid NOT NULL UNIQUE CHECK (idempotency_key <> '00000000-0000-0000-0000-000000000000'),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    completed_at timestamptz,
    last_error_code text,
    traceparent text,
    tracestate text,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (tracestate IS NULL OR traceparent IS NOT NULL)
);
CREATE INDEX activation_jobs_pending_idx
    ON activation_jobs (available_at, assignment_id) WHERE completed_at IS NULL;

CREATE TABLE assignment_audit (
    id uuid PRIMARY KEY,
    assignment_id uuid NOT NULL REFERENCES assignments (id),
    assignment_version bigint NOT NULL CHECK (assignment_version > 0),
    action text NOT NULL CHECK (action IN (
        'OFFERED', 'PENDING_ACTIVATION', 'ACTIVE', 'DECLINED', 'EXPIRED',
        'ACTIVATION_REJECTED', 'CLOSED'
    )),
    actor_type text NOT NULL CHECK (actor_type IN ('SYSTEM', 'AGENT')),
    actor_id uuid,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (assignment_id, assignment_version),
    CHECK ((actor_type = 'SYSTEM' AND actor_id IS NULL) OR
        (actor_type = 'AGENT' AND actor_id IS NOT NULL AND actor_id <> '00000000-0000-0000-0000-000000000000'))
);


CREATE TABLE outbox (
    event_id uuid PRIMARY KEY,
    producer text NOT NULL DEFAULT 'agent-service' CHECK (producer = 'agent-service'),
    topic text NOT NULL DEFAULT 'agent.events' CHECK (topic = 'agent.events'),
    aggregate_type text NOT NULL DEFAULT 'ASSIGNMENT' CHECK (aggregate_type = 'ASSIGNMENT'),
    aggregate_id uuid NOT NULL REFERENCES assignments (id),
    aggregate_version bigint NOT NULL CHECK (aggregate_version > 0),
    event_type text NOT NULL CHECK (event_type = 'AssignmentPublicStatePublished'),
    schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version = 1),
    payload bytea NOT NULL CHECK (octet_length(payload) > 0),
    headers jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (
        jsonb_typeof(headers) = 'object' AND
        headers - 'traceparent' - 'tracestate' = '{}'::jsonb AND
        (NOT (headers ? 'traceparent') OR jsonb_typeof(headers->'traceparent') = 'string') AND
        (NOT (headers ? 'tracestate') OR
            (headers ? 'traceparent' AND jsonb_typeof(headers->'tracestate') = 'string'))
    ),
    created_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    published_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    UNIQUE (producer, aggregate_type, aggregate_id, aggregate_version)
);
CREATE INDEX outbox_pending_idx ON outbox (created_at, event_id) WHERE published_at IS NULL;
CREATE INDEX outbox_aggregate_pending_idx
    ON outbox (aggregate_id, aggregate_version) WHERE published_at IS NULL;

CREATE TABLE processed_events (
    event_id uuid PRIMARY KEY,
    producer text NOT NULL DEFAULT 'client-service' CHECK (producer = 'client-service'),
    topic text NOT NULL DEFAULT 'client.assistance.events' CHECK (topic = 'client.assistance.events'),
    aggregate_type text NOT NULL DEFAULT 'ASSISTANCE' CHECK (aggregate_type = 'ASSISTANCE'),
    aggregate_id uuid NOT NULL,
    aggregate_version bigint NOT NULL CHECK (aggregate_version > 0),
    processed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (producer, aggregate_type, aggregate_id, aggregate_version)
);

CREATE TABLE idempotency_keys (
    actor_id uuid NOT NULL CHECK (actor_id <> '00000000-0000-0000-0000-000000000000'),
    route text NOT NULL CHECK (route <> ''),
    idempotency_key uuid NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    response_status integer NOT NULL CHECK (response_status BETWEEN 200 AND 599),
    response_body jsonb NOT NULL,
    response_headers jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(response_headers) = 'object'),
    assignment_id uuid REFERENCES assignments (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (actor_id, route, idempotency_key),
    CHECK (expires_at > created_at)
);
CREATE INDEX idempotency_keys_expires_idx ON idempotency_keys (expires_at);

-- +goose Down
DROP TABLE idempotency_keys;
DROP TABLE processed_events;
DROP TABLE outbox;
DROP TABLE assignment_audit;
DROP TABLE activation_jobs;
DROP TABLE assignments;
DROP TABLE assistance_requests;
DROP TABLE agent_slots;
DROP TABLE agents;
