-- +goose Up
-- +goose StatementBegin

-- 1. 多方案候选版本表（同项目支持保存/克隆/生成 1~10 份候选标书版本）
CREATE TABLE IF NOT EXISTS bid_plan_variants (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name                TEXT NOT NULL,
  strategy_note       TEXT NOT NULL DEFAULT '',
  service_tier        TEXT NOT NULL DEFAULT 'gold',
  bid_format_mode     TEXT NOT NULL DEFAULT 'open',
  is_active           BOOLEAN NOT NULL DEFAULT false,
  total_words         INTEGER NOT NULL DEFAULT 0,
  estimated_pages     INTEGER NOT NULL DEFAULT 0,
  outline_snapshot    JSONB NOT NULL DEFAULT '{}'::jsonb,
  global_facts        JSONB NOT NULL DEFAULT '[]'::jsonb,
  consistency_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
  docx_asset_id       UUID REFERENCES assets(id) ON DELETE SET NULL,
  latest_score        NUMERIC(5,2),
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_bid_variants_project ON bid_plan_variants (project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bid_variants_tenant  ON bid_plan_variants (tenant_id);

-- 2. AI 模拟评标主任务与总评报告表
CREATE TABLE IF NOT EXISTS bid_evaluations (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  variant_id          UUID REFERENCES bid_plan_variants(id) ON DELETE CASCADE,
  status              TEXT NOT NULL DEFAULT 'pending',
  model_name          TEXT NOT NULL DEFAULT '',
  total_weight        NUMERIC(6,2) NOT NULL DEFAULT 100,
  total_score         NUMERIC(6,2) NOT NULL DEFAULT 0,
  normalized_score    NUMERIC(5,2) NOT NULL DEFAULT 0,
  overall_comment     TEXT NOT NULL DEFAULT '',
  rationality_check   JSONB NOT NULL DEFAULT '{}'::jsonb,
  error_message       TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at        TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_bid_eval_project ON bid_evaluations (project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bid_eval_variant ON bid_evaluations (variant_id);

-- 3. AI 模拟评标逐项得分明细表
CREATE TABLE IF NOT EXISTS bid_evaluation_items (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  evaluation_id       UUID NOT NULL REFERENCES bid_evaluations(id) ON DELETE CASCADE,
  sort_order          INTEGER NOT NULL DEFAULT 0,
  criterion_title     TEXT NOT NULL,
  criterion_detail    TEXT NOT NULL DEFAULT '',
  max_score           NUMERIC(6,2) NOT NULL DEFAULT 0,
  awarded_score       NUMERIC(6,2) NOT NULL DEFAULT 0,
  deduction_reasons   JSONB NOT NULL DEFAULT '[]'::jsonb,
  improvement_tips    JSONB NOT NULL DEFAULT '[]'::jsonb,
  matched_sections    JSONB NOT NULL DEFAULT '[]'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_bid_eval_items_eval ON bid_evaluation_items (evaluation_id, sort_order);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS bid_evaluation_items;
DROP TABLE IF EXISTS bid_evaluations;
DROP TABLE IF EXISTS bid_plan_variants;
-- +goose StatementEnd
