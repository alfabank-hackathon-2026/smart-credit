-- +goose Up
ALTER TABLE processed_events ADD COLUMN payload_hash bytea
    CHECK (octet_length(payload_hash) = 32);

-- +goose Down
ALTER TABLE processed_events DROP COLUMN payload_hash;
