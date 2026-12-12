-- +goose Up
ALTER TABLE blind_checks ADD COLUMN extraction_task JSONB;
ALTER TABLE blind_check_results ADD COLUMN review JSONB;
ALTER TABLE blind_custom_presets ADD COLUMN source JSONB;
ALTER TABLE blind_custom_presets ADD COLUMN tender_markdown TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE blind_custom_presets DROP COLUMN tender_markdown;
ALTER TABLE blind_custom_presets DROP COLUMN source;
ALTER TABLE blind_check_results DROP COLUMN review;
ALTER TABLE blind_checks DROP COLUMN extraction_task;

