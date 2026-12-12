-- +goose Up
-- +goose StatementBegin

-- ============================================================
-- 一项目多方案 / 多文本：bid_documents 主表 + 存量表 document_id 下沉
--
-- 支持 6 类项目内文档：
--   technical_plan     技术标 / 施工组织设计
--   business_response  商务与资信响应文件
--   special_scheme     专项施工方案
--   feasibility_report 可行性研究报告
--   clarification      投标澄清 / 答疑回复
--   custom_text        自定义工程文本
--
-- 不设硬数量上限；兼容平滑迁移已有 bid_plan_variants 与所有历史项目。
-- ============================================================

CREATE TABLE IF NOT EXISTS bid_documents (
    id                            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id                    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    tenant_id                     UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,

    name                          TEXT NOT NULL,
    doc_type                      TEXT NOT NULL DEFAULT 'technical_plan'
                                  CHECK (doc_type IN (
                                      'technical_plan',
                                      'business_response',
                                      'special_scheme',
                                      'feasibility_report',
                                      'clarification',
                                      'custom_text'
                                  )),
    status                        TEXT NOT NULL DEFAULT 'draft'
                                  CHECK (status IN ('draft', 'generating', 'candidate', 'final', 'archived')),
    is_primary                    BOOLEAN NOT NULL DEFAULT false,

    parent_doc_id                 UUID REFERENCES bid_documents(id) ON DELETE SET NULL,
    bid_section_id                TEXT NOT NULL DEFAULT '',
    bid_section_title             TEXT NOT NULL DEFAULT '',

    strategy_note                 TEXT NOT NULL DEFAULT '',
    focus_prompt                  TEXT NOT NULL DEFAULT '',
    bid_format_mode               TEXT NOT NULL DEFAULT 'open'
                                  CHECK (bid_format_mode IN ('open', 'blind')),
    service_tier                  TEXT NOT NULL DEFAULT 'gold',
    target_pages                  INTEGER NOT NULL DEFAULT 0,

    step                          TEXT NOT NULL DEFAULT 'outline-generation',
    outline_node_count            INTEGER NOT NULL DEFAULT 0,
    ai_section_count              INTEGER NOT NULL DEFAULT 0,
    content_count                 INTEGER NOT NULL DEFAULT 0,
    total_words                   INTEGER NOT NULL DEFAULT 0,
    estimated_pages               INTEGER NOT NULL DEFAULT 0,
    consistency_summary           JSONB NOT NULL DEFAULT '{}'::jsonb,
    latest_score                  NUMERIC(5,2),
    latest_docx_asset_id          UUID REFERENCES assets(id) ON DELETE SET NULL,

    outline_project_name          TEXT NOT NULL DEFAULT '',
    outline_project_overview      TEXT NOT NULL DEFAULT '',
    outline_word_control_snapshot JSONB,
    content_generation_runtime    JSONB,
    extra                         JSONB NOT NULL DEFAULT '{}'::jsonb,

    outline_snapshot              JSONB NOT NULL DEFAULT '{}'::jsonb,
    global_facts_override         JSONB,

    created_by                    UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at                    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_bid_documents_project
    ON bid_documents (project_id, doc_type, updated_at DESC)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_bid_documents_tenant
    ON bid_documents (tenant_id)
    WHERE deleted_at IS NULL;

-- 1. 迁移已有 bid_plan_variants 至 bid_documents（保留相同 UUID，兼容已有评标外键）
INSERT INTO bid_documents (
    id, project_id, tenant_id, name, doc_type, status, is_primary,
    strategy_note, bid_format_mode, service_tier,
    total_words, estimated_pages, consistency_summary, latest_score,
    latest_docx_asset_id, outline_snapshot, global_facts_override,
    step, created_at, updated_at
)
SELECT
    v.id,
    v.project_id,
    v.tenant_id,
    v.name,
    'technical_plan',
    CASE WHEN v.is_active THEN 'candidate' ELSE 'candidate' END,
    (v.is_active AND ROW_NUMBER() OVER (PARTITION BY v.project_id, v.is_active ORDER BY v.updated_at DESC, v.created_at DESC) = 1),
    v.strategy_note,
    CASE WHEN v.bid_format_mode = 'blind' THEN 'blind' ELSE 'open' END,
    v.service_tier,
    v.total_words,
    v.estimated_pages,
    v.consistency_summary,
    v.latest_score,
    v.docx_asset_id,
    v.outline_snapshot,
    CASE WHEN jsonb_typeof(v.global_facts) = 'array' AND jsonb_array_length(v.global_facts) > 0 THEN v.global_facts ELSE NULL END,
    CASE WHEN v.total_words > 0 THEN 'content-edit' ELSE 'outline-generation' END,
    v.created_at,
    v.updated_at
FROM bid_plan_variants v
ON CONFLICT (id) DO NOTHING;

-- 2. 为尚无任何 bid_documents 的项目补建默认主方案
INSERT INTO bid_documents (
    project_id, tenant_id, name, doc_type, status, is_primary,
    strategy_note, bid_format_mode, service_tier, target_pages,
    step, created_at, updated_at
)
SELECT
    p.id,
    p.tenant_id,
    '技术标 · 默认主方案',
    'technical_plan',
    'draft',
    true,
    '项目默认技术标编制方案',
    COALESCE(NULLIF(cfg.bid_format_mode, ''), 'open'),
    COALESCE(NULLIF(cfg.service_tier, ''), 'gold'),
    COALESCE(cfg.target_pages, 0),
    COALESCE(NULLIF(meta.step, ''), 'document-analysis'),
    p.created_at,
    p.updated_at
FROM projects p
LEFT JOIN technical_plan_meta meta ON meta.project_id = p.id
LEFT JOIN technical_plan_generation_config cfg ON cfg.project_id = p.id
WHERE p.deleted_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM bid_documents d
      WHERE d.project_id = p.id AND d.deleted_at IS NULL
  );

-- 3. 若某项目存在 bid_documents 但没有 is_primary = true，选中最新一条为主方案
WITH ranked AS (
    SELECT id, project_id,
           ROW_NUMBER() OVER (PARTITION BY project_id ORDER BY updated_at DESC, created_at DESC) AS rn
    FROM bid_documents
    WHERE deleted_at IS NULL
      AND project_id NOT IN (
          SELECT project_id FROM bid_documents WHERE is_primary = true AND deleted_at IS NULL
      )
)
UPDATE bid_documents d
SET is_primary = true
FROM ranked r
WHERE d.id = r.id AND r.rn = 1;

-- 4. 若历史项目已创建过可行性研究报告，则同步在 bid_documents 中登记对应文档条目
INSERT INTO bid_documents (
    project_id, tenant_id, name, doc_type, status, is_primary,
    strategy_note, step, created_at, updated_at
)
SELECT
    f.project_id,
    f.tenant_id,
    '可行性研究报告',
    'feasibility_report',
    'draft',
    false,
    '项目可行性研究报告编制文稿',
    COALESCE(NULLIF(f.step, ''), 'materials'),
    f.created_at,
    f.updated_at
FROM feasibility_reports f
JOIN projects p ON p.id = f.project_id AND p.deleted_at IS NULL
WHERE NOT EXISTS (
    SELECT 1 FROM bid_documents d
    WHERE d.project_id = f.project_id
      AND d.doc_type = 'feasibility_report'
      AND d.deleted_at IS NULL
);

-- 5. 同项目唯一主投标方案部分索引
CREATE UNIQUE INDEX IF NOT EXISTS idx_bid_documents_single_primary
    ON bid_documents (project_id)
    WHERE is_primary = true AND deleted_at IS NULL;

-- ============================================================
-- 6. 存量表下沉 document_id & active_document_id（Phase 2 数据模型一次到位）
-- ============================================================
ALTER TABLE technical_plan_meta
    ADD COLUMN IF NOT EXISTS active_document_id UUID REFERENCES bid_documents(id) ON DELETE SET NULL;

ALTER TABLE technical_plan_outline_nodes
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE CASCADE;

ALTER TABLE technical_plan_content_sections
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE CASCADE;

ALTER TABLE technical_plan_generation_config
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE CASCADE;

ALTER TABLE technical_plan_tasks
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE CASCADE;

ALTER TABLE project_engineering_charts
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE SET NULL;

ALTER TABLE assets
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE SET NULL;

ALTER TABLE bid_evaluations
    ADD COLUMN IF NOT EXISTS document_id UUID REFERENCES bid_documents(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_tp_outline_document ON technical_plan_outline_nodes (document_id, parent_node_id, sort_order) WHERE document_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tp_sections_document ON technical_plan_content_sections (document_id, status) WHERE document_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tp_gen_config_document ON technical_plan_generation_config (document_id) WHERE document_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tp_tasks_document ON technical_plan_tasks (document_id, type) WHERE document_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_eng_charts_document ON project_engineering_charts (document_id) WHERE document_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_assets_document ON assets (document_id, created_at DESC) WHERE document_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bid_eval_document ON bid_evaluations (document_id) WHERE document_id IS NOT NULL;

-- 回填历史数据的 document_id / active_document_id
UPDATE technical_plan_meta m
SET active_document_id = d.id
FROM bid_documents d
WHERE d.project_id = m.project_id AND d.is_primary = true AND d.deleted_at IS NULL
  AND m.active_document_id IS NULL;

UPDATE technical_plan_outline_nodes n
SET document_id = d.id
FROM bid_documents d
WHERE d.project_id = n.project_id AND d.is_primary = true AND d.deleted_at IS NULL
  AND n.document_id IS NULL;

UPDATE technical_plan_content_sections s
SET document_id = d.id
FROM bid_documents d
WHERE d.project_id = s.project_id AND d.is_primary = true AND d.deleted_at IS NULL
  AND s.document_id IS NULL;

UPDATE technical_plan_generation_config c
SET document_id = d.id
FROM bid_documents d
WHERE d.project_id = c.project_id AND d.is_primary = true AND d.deleted_at IS NULL
  AND c.document_id IS NULL;

UPDATE bid_evaluations e
SET document_id = e.variant_id
WHERE e.variant_id IS NOT NULL AND e.document_id IS NULL
  AND EXISTS (SELECT 1 FROM bid_documents d WHERE d.id = e.variant_id);

UPDATE assets a
SET document_id = d.id
FROM bid_documents d
WHERE a.project_id = d.project_id
  AND d.is_primary = true AND d.deleted_at IS NULL
  AND a.kind = 'export'
  AND a.document_id IS NULL;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_bid_eval_document;
DROP INDEX IF EXISTS idx_assets_document;
DROP INDEX IF EXISTS idx_eng_charts_document;
DROP INDEX IF EXISTS idx_tp_tasks_document;
DROP INDEX IF EXISTS idx_tp_gen_config_document;
DROP INDEX IF EXISTS idx_tp_sections_document;
DROP INDEX IF EXISTS idx_tp_outline_document;

ALTER TABLE bid_evaluations DROP COLUMN IF EXISTS document_id;
ALTER TABLE assets DROP COLUMN IF EXISTS document_id;
ALTER TABLE project_engineering_charts DROP COLUMN IF EXISTS document_id;
ALTER TABLE technical_plan_tasks DROP COLUMN IF EXISTS document_id;
ALTER TABLE technical_plan_generation_config DROP COLUMN IF EXISTS document_id;
ALTER TABLE technical_plan_content_sections DROP COLUMN IF EXISTS document_id;
ALTER TABLE technical_plan_outline_nodes DROP COLUMN IF EXISTS document_id;
ALTER TABLE technical_plan_meta DROP COLUMN IF EXISTS active_document_id;

DROP TABLE IF EXISTS bid_documents;
-- +goose StatementEnd
