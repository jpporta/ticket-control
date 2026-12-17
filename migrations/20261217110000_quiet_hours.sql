-- +goose Up
-- +goose StatementBegin
INSERT INTO config (key, value) VALUES
('quiet-hours', '{"enabled": true, "start": "22:00", "end": "07:00", "timezone": "America/Sao_Paulo"}')
ON CONFLICT (key) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM config WHERE key = 'quiet-hours';
-- +goose StatementEnd
