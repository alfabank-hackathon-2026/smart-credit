-- +goose Up
COMMENT ON TABLE products IS 'Версии кредитных продуктов, их условия и видимость в банковском каталоге.';
COMMENT ON TABLE product_rules IS 'Правила проверки и формирования предложений для конкретной версии продукта.';
COMMENT ON TABLE cases IS 'Банковские дела по заявкам со снимками данных, текущим состоянием и расписанием обработки.';
COMMENT ON TABLE enrichment_results IS 'Результаты обогащения данных по делу ответами из внешних источников.';
COMMENT ON TABLE score_results IS 'Результаты скоринга и факторы, использованные при оценке заявки.';
COMMENT ON TABLE decisions IS 'Автоматические и ручные решения банка, включая основания и параметры предложения.';
COMMENT ON TABLE info_requests IS 'Созданные банком запросы дополнительных сведений и статусы их исполнения.';
COMMENT ON TABLE offers IS 'Предложения банка, их условия, сроки действия и ответы клиента.';
COMMENT ON TABLE audit_log IS 'Упорядоченная история действий и переходов состояния по банковским делам.';
COMMENT ON TABLE outbox IS 'Банковские события для публикации в Kafka после фиксации бизнес-операции.';
COMMENT ON TABLE processed_events IS 'Идентификаторы обработанных клиентских событий для защиты от повторной обработки.';
COMMENT ON TABLE idempotency_keys IS 'Ключи и сохранённые результаты команд банковского API для безопасного повтора.';
COMMENT ON TABLE scoring_attempts IS 'Попытки скоринга по ревизиям входных данных и состояние обработки каждой попытки.';
COMMENT ON TABLE catalog_publication IS 'Состояние публикации каталога, позволяющее отправлять обновление при изменении продуктов.';
COMMENT ON TABLE assessments IS 'Оценки денежных потоков и варианты финансирования для банковских дел.';
COMMENT ON TABLE assessment_commands IS 'Команды пересчёта оценки и данные для их идемпотентного выполнения.';

-- +goose Down
COMMENT ON TABLE products IS NULL;
COMMENT ON TABLE product_rules IS NULL;
COMMENT ON TABLE cases IS NULL;
COMMENT ON TABLE enrichment_results IS NULL;
COMMENT ON TABLE score_results IS NULL;
COMMENT ON TABLE decisions IS NULL;
COMMENT ON TABLE info_requests IS NULL;
COMMENT ON TABLE offers IS NULL;
COMMENT ON TABLE audit_log IS NULL;
COMMENT ON TABLE outbox IS NULL;
COMMENT ON TABLE processed_events IS NULL;
COMMENT ON TABLE idempotency_keys IS NULL;
COMMENT ON TABLE scoring_attempts IS NULL;
COMMENT ON TABLE catalog_publication IS NULL;
COMMENT ON TABLE assessments IS NULL;
COMMENT ON TABLE assessment_commands IS NULL;
