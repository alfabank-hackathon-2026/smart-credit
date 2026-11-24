-- +goose Up
ALTER TABLE outbox
    ADD COLUMN traceparent text NOT NULL DEFAULT '',
    ADD COLUMN tracestate text NOT NULL DEFAULT '';

ALTER TABLE cases
    ADD COLUMN pipeline_traceparent text NOT NULL DEFAULT '',
    ADD COLUMN pipeline_tracestate text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE cases DROP COLUMN pipeline_tracestate, DROP COLUMN pipeline_traceparent;
ALTER TABLE outbox DROP COLUMN tracestate, DROP COLUMN traceparent;
