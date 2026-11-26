-- +goose Up
ALTER TABLE duplicate_checks ADD COLUMN file_selections JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE duplicate_checks DROP COLUMN file_selections;
