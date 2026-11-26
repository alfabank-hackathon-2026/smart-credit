-- +goose Up
CREATE INDEX client_assistances_org_created ON client_assistances (org_id, created_at DESC, id DESC);
CREATE INDEX client_assistances_application_created ON client_assistances (org_id, application_id, created_at DESC, id DESC)
    WHERE application_id IS NOT NULL;

-- +goose Down
DROP INDEX client_assistances_application_created;
DROP INDEX client_assistances_org_created;
