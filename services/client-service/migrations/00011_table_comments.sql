-- +goose Up
COMMENT ON TABLE companies IS 'Профили организаций клиентов с регистрационными и финансовыми сведениями.';
COMMENT ON TABLE products IS 'Клиентская проекция опубликованного банком каталога кредитных продуктов.';
COMMENT ON TABLE applications IS 'Черновики, отправленные заявки и их состояние в клиентском кабинете.';
COMMENT ON TABLE application_documents IS 'Метаданные и ключи хранения документов, приложенных к заявкам.';
COMMENT ON TABLE info_requests IS 'Клиентская проекция запросов банка на дополнительные сведения.';
COMMENT ON TABLE offers IS 'Клиентская проекция условий, статусов и сроков действия предложений банка.';
COMMENT ON TABLE timeline_entries IS 'История событий и сообщений по заявке, доступная клиенту.';
COMMENT ON TABLE outbox IS 'События клиента для публикации в Kafka после фиксации бизнес-операции.';
COMMENT ON TABLE processed_events IS 'Идентификаторы обработанных банковских событий для защиты от повторной обработки.';
COMMENT ON TABLE idempotency_keys IS 'Ключи и сохранённые ответы клиентского API для безопасного повтора команд.';
COMMENT ON TABLE deleted_drafts IS 'Записи об удалённых черновиках и задания на очистку их документов.';
COMMENT ON TABLE credit_needs IS 'Кредитные потребности организаций и их связь с исходными заявками.';
COMMENT ON TABLE client_assistances IS 'Запросы помощи по кредитной потребности, состояние согласия и сведения о закрытии.';
COMMENT ON TABLE assistance_outbox IS 'События запросов помощи для публикации в Kafka.';
COMMENT ON TABLE client_loans IS 'Клиентская проекция кредитов, их статусов и истории.';
COMMENT ON TABLE client_loan_list_versions IS 'Версии списка кредитов по организациям для применения банковских обновлений.';
COMMENT ON TABLE client_loan_pending_requests IS 'Ожидающие обработки запросы на транш или погашение по кредиту.';
COMMENT ON TABLE client_loan_commands IS 'Сохранённые ответы на команды по кредитам для идемпотентного повторения.';

-- +goose Down
COMMENT ON TABLE companies IS NULL;
COMMENT ON TABLE products IS NULL;
COMMENT ON TABLE applications IS NULL;
COMMENT ON TABLE application_documents IS NULL;
COMMENT ON TABLE info_requests IS NULL;
COMMENT ON TABLE offers IS NULL;
COMMENT ON TABLE timeline_entries IS NULL;
COMMENT ON TABLE outbox IS NULL;
COMMENT ON TABLE processed_events IS NULL;
COMMENT ON TABLE idempotency_keys IS NULL;
COMMENT ON TABLE deleted_drafts IS NULL;
COMMENT ON TABLE credit_needs IS NULL;
COMMENT ON TABLE client_assistances IS NULL;
COMMENT ON TABLE assistance_outbox IS NULL;
COMMENT ON TABLE client_loans IS NULL;
COMMENT ON TABLE client_loan_list_versions IS NULL;
COMMENT ON TABLE client_loan_pending_requests IS NULL;
COMMENT ON TABLE client_loan_commands IS NULL;
