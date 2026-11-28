-- +goose Up
-- A signature belongs to one offer; a replacement offer needs fresh agreement.
ALTER TABLE timeline_entries ADD COLUMN offer_id uuid REFERENCES offers(id);
COMMENT ON COLUMN timeline_entries.offer_id IS 'Предложение, которое клиент подписал; старые записи сохраняют NULL.';

-- +goose Down
ALTER TABLE timeline_entries DROP COLUMN offer_id;
