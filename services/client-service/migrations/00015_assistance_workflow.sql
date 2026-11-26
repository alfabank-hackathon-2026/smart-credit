-- +goose Up
COMMENT ON TABLE client_assignment_states IS 'Клиентская проекция состояния назначения из событий агента.';
COMMENT ON TABLE client_agent_processed_events IS 'Дедупликация событий назначений агента.';
COMMENT ON TABLE client_assistance_grants IS 'Согласованные области доступа агента и их версии.';
CREATE TABLE assistance_recommendations (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 snapshot jsonb NOT NULL
);
CREATE INDEX assistance_recommendation_latest ON assistance_recommendations(assistance_id,created_at DESC,id DESC);
CREATE TABLE assistance_change_sets (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 application_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 snapshot jsonb NOT NULL
);
CREATE INDEX assistance_package_latest ON assistance_change_sets(assistance_id,created_at DESC,id DESC);
CREATE TABLE assistance_prepared_documents (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 grant_id uuid NOT NULL,
 application_id uuid NOT NULL,
 storage_bucket text NOT NULL,
 storage_key text NOT NULL,
 metadata jsonb NOT NULL,
 applied_at timestamptz,
 expires_at timestamptz NOT NULL DEFAULT (now()+interval '24 hours'),
 created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE applications ADD COLUMN source_application_id uuid;
CREATE TABLE assistance_workflow_audit (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 actor_id uuid NOT NULL,
 action text NOT NULL,
 resource_id uuid,
 occurred_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE assistance_recommendations IS 'Версии рекомендаций агента и решения клиента.';
COMMENT ON TABLE assistance_change_sets IS 'Пакеты изменений относительно просмотренной версии заявки.';
COMMENT ON TABLE assistance_prepared_documents IS 'Временные документы агента до подтверждения клиентом; срок хранения 24 часа.';
COMMENT ON TABLE assistance_workflow_audit IS 'Неизменяемая история действий в клиентском сопровождении.';

CREATE TABLE assistance_milestones (
 id uuid PRIMARY KEY,
 assistance_id uuid NOT NULL REFERENCES client_assistances(id),
 application_id uuid NOT NULL,
 stage text NOT NULL,
 resource_id uuid NOT NULL,
 snapshot jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(assistance_id,application_id,stage,resource_id)
);
COMMENT ON TABLE assistance_milestones IS 'Подтверждённые факты работы агента без финансовых данных и расчёта наград.';

-- +goose Down
COMMENT ON TABLE client_assignment_states IS NULL;
COMMENT ON TABLE client_agent_processed_events IS NULL;
COMMENT ON TABLE client_assistance_grants IS NULL;
DROP TABLE assistance_milestones;
DROP TABLE assistance_workflow_audit;
ALTER TABLE applications DROP COLUMN source_application_id;
DROP TABLE assistance_prepared_documents;
DROP TABLE assistance_change_sets;
DROP TABLE assistance_recommendations;
