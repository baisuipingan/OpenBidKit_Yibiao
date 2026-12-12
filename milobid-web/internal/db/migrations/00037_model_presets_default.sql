-- +goose Up
-- +goose StatementBegin

-- 取消白银/黄金默认档位，改为默认空字符串（跟随工作区默认模型，或选中管理员配置的模型预设 ID）
ALTER TABLE technical_plan_generation_config
  ALTER COLUMN service_tier SET DEFAULT '';

ALTER TABLE bid_plan_variants
  ALTER COLUMN service_tier SET DEFAULT '';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE technical_plan_generation_config
  ALTER COLUMN service_tier SET DEFAULT 'gold';

ALTER TABLE bid_plan_variants
  ALTER COLUMN service_tier SET DEFAULT 'gold';

-- +goose StatementEnd
