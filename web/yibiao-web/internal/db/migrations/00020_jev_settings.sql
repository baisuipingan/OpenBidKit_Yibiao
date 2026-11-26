-- +goose Up
ALTER TABLE tenant_settings
    ADD COLUMN jev_base_url TEXT NOT NULL DEFAULT 'https://api.typesafe.ai/v1/systemone',
    ADD COLUMN jev_model_name TEXT NOT NULL DEFAULT 'jev-latest';
ALTER TABLE tenant_secrets ADD COLUMN jev_api_key BYTEA;

-- +goose Down
ALTER TABLE tenant_secrets DROP COLUMN jev_api_key;
ALTER TABLE tenant_settings DROP COLUMN jev_model_name, DROP COLUMN jev_base_url;
