-- +goose Up
COMMENT ON TABLE agents IS 'Агенты и их доступность для новых назначений.';
COMMENT ON TABLE agent_slots IS 'Слоты агента, ограничивающие число одновременных назначений.';
COMMENT ON TABLE assistance_requests IS 'Клиентские запросы на сопровождение, их состояние и очередь назначения агента.';
COMMENT ON TABLE assignments IS 'Предложения агентам взять сопровождение, состояния назначений и ссылки на разрешения клиента.';
COMMENT ON TABLE activation_jobs IS 'Задания на активацию принятых назначений с расписанием повторных попыток.';
COMMENT ON TABLE assignment_audit IS 'История переходов состояния назначений с указанием инициатора и времени.';
COMMENT ON TABLE outbox IS 'События об изменениях назначений для публикации в Kafka после фиксации операции.';
COMMENT ON TABLE processed_events IS 'Обработанные события клиентского сопровождения для защиты от повторной обработки.';
COMMENT ON TABLE idempotency_keys IS 'Ключи и сохранённые ответы команд агента для безопасного повтора запроса.';
COMMENT ON TABLE agent_coin_ledger IS 'Неизменяемый журнал начислений монет агентам за подтверждённые этапы сопровождения.';

-- +goose Down
COMMENT ON TABLE agents IS NULL;
COMMENT ON TABLE agent_slots IS NULL;
COMMENT ON TABLE assistance_requests IS NULL;
COMMENT ON TABLE assignments IS NULL;
COMMENT ON TABLE activation_jobs IS NULL;
COMMENT ON TABLE assignment_audit IS NULL;
COMMENT ON TABLE outbox IS NULL;
COMMENT ON TABLE processed_events IS NULL;
COMMENT ON TABLE idempotency_keys IS NULL;
COMMENT ON TABLE agent_coin_ledger IS NULL;
