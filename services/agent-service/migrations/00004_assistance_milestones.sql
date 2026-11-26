-- +goose Up
ALTER TABLE assistance_requests ADD COLUMN milestones jsonb NOT NULL DEFAULT '[]'::jsonb;
COMMENT ON COLUMN assistance_requests.milestones IS 'Публичные факты работы агента без финансовых данных клиента и без расчёта наград.';

ALTER TABLE assignment_audit DROP CONSTRAINT assignment_audit_action_check;
ALTER TABLE assignment_audit ADD CONSTRAINT assignment_audit_action_check CHECK (action IN (
 'OFFERED','PENDING_ACTIVATION','ACTIVE','DECLINED','EXPIRED','ACTIVATION_REJECTED','CLOSED','SCOPE_CHANGED'
));

-- +goose Down
ALTER TABLE assignment_audit DROP CONSTRAINT assignment_audit_action_check;
ALTER TABLE assignment_audit ADD CONSTRAINT assignment_audit_action_check CHECK (action IN (
 'OFFERED','PENDING_ACTIVATION','ACTIVE','DECLINED','EXPIRED','ACTIVATION_REJECTED','CLOSED'
));
ALTER TABLE assistance_requests DROP COLUMN milestones;
