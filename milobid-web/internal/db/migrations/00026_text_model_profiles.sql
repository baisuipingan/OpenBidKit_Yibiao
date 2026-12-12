-- +goose Up
ALTER TABLE tenant_secrets ADD COLUMN text_model_profile_keys BYTEA;

-- +goose Down
ALTER TABLE tenant_secrets DROP COLUMN text_model_profile_keys;
