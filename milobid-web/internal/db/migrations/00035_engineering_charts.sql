-- +goose Up
-- +goose StatementBegin

-- milobid v2 Phase 2C：施工进度计划与现场总平面布置图件表
CREATE TABLE IF NOT EXISTS project_engineering_charts (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id      UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id       UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  chart_type      TEXT NOT NULL,                               -- 'schedule_gantt' | 'schedule_network' | 'site_layout'
  title           TEXT NOT NULL,                               -- 图件标题（同时作为 Word 图注）
  section_id      TEXT NOT NULL DEFAULT '',                    -- 绑定的目录小节 ID（导出时自动嵌入该节）
  grayscale       BOOLEAN NOT NULL DEFAULT false,              -- true 时输出暗标黑白高对比图
  spec_json       JSONB NOT NULL DEFAULT '{}'::jsonb,          -- 结构化工序数据或底图+标注矢量数据
  rendered_asset  UUID REFERENCES assets(id) ON DELETE SET NULL, -- 渲染后的高清 PNG 资产
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_eng_charts_project ON project_engineering_charts (project_id, chart_type);
CREATE INDEX IF NOT EXISTS idx_eng_charts_tenant ON project_engineering_charts (tenant_id);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS project_engineering_charts;
-- +goose StatementEnd
