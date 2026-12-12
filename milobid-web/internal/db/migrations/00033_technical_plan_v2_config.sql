-- +goose Up
-- +goose StatementBegin

-- 扩展 technical_plan_generation_config：支持明暗标模式、服务档位与目标页数（milobid v2 Phase 2A）
ALTER TABLE technical_plan_generation_config
  ADD COLUMN IF NOT EXISTS bid_format_mode TEXT NOT NULL DEFAULT 'open',
  ADD COLUMN IF NOT EXISTS service_tier    TEXT NOT NULL DEFAULT 'gold',
  ADD COLUMN IF NOT EXISTS target_pages    INTEGER NOT NULL DEFAULT 0;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE technical_plan_generation_config
  DROP COLUMN IF EXISTS target_pages,
  DROP COLUMN IF EXISTS service_tier,
  DROP COLUMN IF EXISTS bid_format_mode;

-- +goose StatementEnd
