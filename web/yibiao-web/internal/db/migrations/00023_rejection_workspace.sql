-- +goose Up
ALTER TABLE rejection_checks
  ADD COLUMN tender_source TEXT NOT NULL DEFAULT '',
  ADD COLUMN extraction_source TEXT NOT NULL DEFAULT 'ai',
  ADD COLUMN active_document_tab TEXT NOT NULL DEFAULT 'tender',
  ADD COLUMN active_check_result_tab TEXT NOT NULL DEFAULT 'rejection';
ALTER TABLE rejection_runs ADD COLUMN input_revision TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE rejection_runs DROP COLUMN input_revision;
ALTER TABLE rejection_checks DROP COLUMN tender_source, DROP COLUMN extraction_source,
  DROP COLUMN active_document_tab, DROP COLUMN active_check_result_tab;
