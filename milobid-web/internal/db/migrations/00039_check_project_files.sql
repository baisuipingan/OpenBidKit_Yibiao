-- +goose Up
ALTER TABLE rejection_checks ADD COLUMN bid_asset_ids JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE rejection_checks DROP COLUMN bid_asset_ids;
