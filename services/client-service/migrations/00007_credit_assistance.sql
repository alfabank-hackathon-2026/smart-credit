-- +goose Up
CREATE TABLE credit_needs (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL,
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    source_application_id uuid UNIQUE,
    source_application_version bigint CHECK (source_application_version > 0),
    product_id uuid,
    purpose text CHECK (purpose IN ('WORKING_CAPITAL','EQUIPMENT','EXPANSION','OTHER')),
    purpose_description text CHECK (char_length(purpose_description) <= 1000),
    requested_amount_kopecks bigint CHECK (requested_amount_kopecks > 0),
    requested_term_months bigint CHECK (requested_term_months > 0),
    max_payment_kopecks bigint CHECK (max_payment_kopecks > 0),
    minimum_useful_amount_kopecks bigint CHECK (minimum_useful_amount_kopecks > 0),
    UNIQUE (org_id, id),
    CHECK ((source_application_id IS NULL) = (source_application_version IS NULL))
);

CREATE TABLE client_assistances (
    id uuid PRIMARY KEY,
    request_id uuid NOT NULL UNIQUE,
    org_id uuid NOT NULL,
    need_id uuid NOT NULL,
    application_id uuid,
    requested_by uuid NOT NULL,
    consent_version bigint NOT NULL CHECK (consent_version > 0),
    request_version bigint NOT NULL DEFAULT 1 CHECK (request_version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    close_reason text,
    CHECK ((closed_at IS NULL) = (close_reason IS NULL)),
    FOREIGN KEY (org_id, need_id) REFERENCES credit_needs (org_id, id)
);

CREATE UNIQUE INDEX assistance_open_need ON client_assistances(need_id) WHERE closed_at IS NULL;
CREATE UNIQUE INDEX assistance_open_application ON client_assistances(application_id)
    WHERE application_id IS NOT NULL AND closed_at IS NULL;

CREATE TABLE assistance_outbox (
    event_id uuid PRIMARY KEY,
    producer text NOT NULL DEFAULT 'client-service',
    aggregate_type text NOT NULL,
    aggregate_id uuid NOT NULL,
    aggregate_version bigint NOT NULL CHECK (aggregate_version > 0),
    topic text NOT NULL DEFAULT 'client.assistance.events' CHECK (topic = 'client.assistance.events'),
    event_type text NOT NULL,
    payload bytea NOT NULL,
    headers jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    published_at timestamptz,
    UNIQUE (producer, aggregate_type, aggregate_id, aggregate_version)
);

-- +goose Down
DROP TABLE assistance_outbox;
DROP TABLE client_assistances;
DROP TABLE credit_needs;
