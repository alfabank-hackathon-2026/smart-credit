-- +goose Up
ALTER TABLE users
    DROP CONSTRAINT users_role_check,
    DROP CONSTRAINT users_check,
    ADD CONSTRAINT users_role_check CHECK (role IN ('CLIENT', 'ANALYST', 'ADMIN', 'AGENT')),
    ADD CONSTRAINT users_role_org_check CHECK ((role = 'CLIENT') = (org_id IS NOT NULL));

-- +goose Down
-- Restoring the original constraints fails if any AGENT accounts still exist.
ALTER TABLE users
    DROP CONSTRAINT users_role_check,
    DROP CONSTRAINT users_role_org_check,
    ADD CONSTRAINT users_role_check CHECK (role IN ('CLIENT', 'ANALYST', 'ADMIN')),
    ADD CONSTRAINT users_check CHECK ((role = 'CLIENT' AND org_id IS NOT NULL) OR
                                     (role IN ('ANALYST', 'ADMIN') AND org_id IS NULL));
