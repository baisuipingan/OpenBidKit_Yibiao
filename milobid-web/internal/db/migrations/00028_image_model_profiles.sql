-- +goose Up
ALTER TABLE tenant_secrets ADD COLUMN image_model_profile_keys BYTEA;

-- +goose Down
ALTER TABLE tenant_secrets DROP COLUMN image_model_profile_keys;
