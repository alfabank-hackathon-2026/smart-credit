-- +goose Up
COMMENT ON TABLE application_securities IS 'Залоги и поручительства по кредитным заявкам и результаты их проверки.';
COMMENT ON TABLE loans IS 'Текущее состояние кредитов, лимиты, резервы, остаток основного долга и начисленные проценты.';
COMMENT ON TABLE loan_requests IS 'Запросы на выдачу траншей, плановое и досрочное погашение, а также результаты их обработки.';
COMMENT ON TABLE loan_schedule IS 'График платежей по кредиту с плановыми и погашенными суммами основного долга и процентов.';
COMMENT ON TABLE loan_transactions IS 'Неизменяемый журнал выдач, начислений процентов и погашений по кредитам.';
COMMENT ON TABLE loan_audit IS 'Неизменяемая история действий по кредитам с привязкой к версии, инициатору и операции.';
COMMENT ON TABLE loan_processed_events IS 'Обработанные команды по кредитам с версиями и отпечатками для защиты от повторной обработки.';
COMMENT ON TABLE loan_idempotency IS 'Ключи и сохранённые ответы на операции по кредитам для безопасного повтора запросов.';
COMMENT ON TABLE loan_outbox IS 'События обслуживания кредитов для публикации в Kafka после фиксации операции.';

-- +goose Down
COMMENT ON TABLE application_securities IS NULL;
COMMENT ON TABLE loans IS NULL;
COMMENT ON TABLE loan_requests IS NULL;
COMMENT ON TABLE loan_schedule IS NULL;
COMMENT ON TABLE loan_transactions IS NULL;
COMMENT ON TABLE loan_audit IS NULL;
COMMENT ON TABLE loan_processed_events IS NULL;
COMMENT ON TABLE loan_idempotency IS NULL;
COMMENT ON TABLE loan_outbox IS NULL;
