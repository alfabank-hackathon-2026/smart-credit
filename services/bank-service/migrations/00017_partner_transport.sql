-- +goose Up
CREATE TABLE partner_stream_versions (
    topic text NOT NULL,
    aggregate_id uuid NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    PRIMARY KEY (topic, aggregate_id)
);
CREATE TABLE partner_stream_outbox (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id uuid NOT NULL UNIQUE,
    topic text NOT NULL,
    aggregate_id uuid NOT NULL,
    version bigint NOT NULL,
    payload bytea NOT NULL,
    UNIQUE (topic, aggregate_id, version)
);

COMMENT ON TABLE partner_stream_versions IS 'Last sequence number issued per partner topic and aggregate.';
COMMENT ON TABLE partner_stream_outbox IS 'Durable partner events waiting for confirmed Kafka publication.';

-- +goose Down
DROP TABLE partner_stream_outbox;
DROP TABLE partner_stream_versions;
