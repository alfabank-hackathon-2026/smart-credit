-- +goose Up
ALTER TABLE audit_log DROP CONSTRAINT audit_log_actor_type_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_actor_type_check CHECK(actor_type IN ('SYSTEM','ANALYST','CLIENT','AGENT'));
-- +goose Down
-- An audit with real AGENT actors prevents an unsafe rollback/relabel.
ALTER TABLE audit_log DROP CONSTRAINT audit_log_actor_type_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_actor_type_check CHECK(actor_type IN ('SYSTEM','ANALYST','CLIENT'));
