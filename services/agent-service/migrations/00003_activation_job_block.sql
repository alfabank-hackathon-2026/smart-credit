-- +goose Up
-- A final refusal without a defined assignment transition requires reconciliation.
-- Keep the accepted assignment and its slot until an authoritative close or resolution.
ALTER TABLE activation_jobs ADD COLUMN blocked_at timestamptz;

-- +goose Down
ALTER TABLE activation_jobs DROP COLUMN blocked_at;
