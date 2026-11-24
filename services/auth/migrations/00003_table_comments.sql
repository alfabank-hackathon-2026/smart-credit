-- +goose Up
COMMENT ON TABLE organizations IS 'Организации клиентов, к которым привязаны учётные записи и права.';
COMMENT ON TABLE users IS 'Учётные записи, роли, хеши паролей и право клиента на отправку заявки.';
COMMENT ON TABLE refresh_tokens IS 'Хеши refresh-токенов и сроки действия пользовательских сессий.';

-- +goose Down
COMMENT ON TABLE organizations IS NULL;
COMMENT ON TABLE users IS NULL;
COMMENT ON TABLE refresh_tokens IS NULL;
