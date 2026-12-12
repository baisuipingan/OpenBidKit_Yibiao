# 02 · AI 模拟评标引擎、多方案择优与图纸/清单解析规范（Phase 2B）

> **目标**：把会议纪要中的三大核心业务能力从“概念/前端占位”做成**真实可跑通、可落库、可验证的 Go 后端 + PostgreSQL + 前端闭环**：  
> ① **多方案版本快照（支持 5–10 份候选版本）**；  
> ② **独立 AI 模拟评标打分引擎（按招标评分办法逐条打分）**；  
> ③ **工程图纸（图片多模态）与工程量清单（Excel 结构化）增强解析**。

---

## 一、数据库设计（Migration `00033_bid_variants_and_evaluation.sql`）

遵循 `web/milobid-web/internal/db/migrations/` 现有规范（Goose + UUID + `tenant_id` / `project_id` + `TIMESTAMPTZ` + `JSONB`）：

```sql
-- +goose Up
-- +goose StatementBegin

-- 1. 扩展 technical_plan_generation_config：支持明暗标模式、服务档位与目标页数
ALTER TABLE technical_plan_generation_config
  ADD COLUMN IF NOT EXISTS bid_format_mode TEXT NOT NULL DEFAULT 'open',   -- 'open' 明标 | 'blind' 暗标
  ADD COLUMN IF NOT EXISTS service_tier    TEXT NOT NULL DEFAULT 'gold',   -- 'silver' 白银极速 | 'gold' 黄金精编
  ADD COLUMN IF NOT EXISTS target_pages    INTEGER NOT NULL DEFAULT 0;     -- 0 表示按字数，>0 表示目标页数

-- 2. 多方案候选版本表（同项目支持保存/克隆/生成 1~10 份候选标书版本）
CREATE TABLE bid_plan_variants (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  name                TEXT NOT NULL,                             -- 例如 "方案 V1（黄金精编）"
  strategy_note       TEXT NOT NULL DEFAULT '',                  -- 策略说明（侧重点/篇幅/模型档位）
  service_tier        TEXT NOT NULL DEFAULT 'gold',              -- 'silver' | 'gold'
  bid_format_mode     TEXT NOT NULL DEFAULT 'open',              -- 'open' | 'blind'
  is_active           BOOLEAN NOT NULL DEFAULT false,            -- 是否为当前主投标版本
  total_words         INTEGER NOT NULL DEFAULT 0,
  estimated_pages     INTEGER NOT NULL DEFAULT 0,
  outline_snapshot    JSONB NOT NULL DEFAULT '{}'::jsonb,        -- 完整目录与每节正文快照
  global_facts        JSONB NOT NULL DEFAULT '[]'::jsonb,        -- 全局事实快照
  consistency_summary JSONB NOT NULL DEFAULT '{}'::jsonb,        -- 高/中/低风险统计摘要
  docx_asset_id       UUID REFERENCES assets(id) ON DELETE SET NULL,
  latest_score        NUMERIC(5,2),                              -- 最近一次模拟评标总分
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_bid_variants_project ON bid_plan_variants (project_id, created_at DESC);
CREATE INDEX idx_bid_variants_tenant  ON bid_plan_variants (tenant_id);

-- 3. AI 模拟评标主任务与总评报告表
CREATE TABLE bid_evaluations (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  variant_id          UUID REFERENCES bid_plan_variants(id) ON DELETE CASCADE, -- NULL 表示评估当前工作副本
  status              TEXT NOT NULL DEFAULT 'pending',           -- pending | running | success | error
  model_name          TEXT NOT NULL DEFAULT '',
  total_weight        NUMERIC(6,2) NOT NULL DEFAULT 100,         -- 评分办法满分（如 60 或 100）
  total_score         NUMERIC(6,2) NOT NULL DEFAULT 0,           -- 模拟总得分
  normalized_score    NUMERIC(5,2) NOT NULL DEFAULT 0,           -- 折算百分制得分（便于横向对比）
  overall_comment     TEXT NOT NULL DEFAULT '',                  -- 评标专家综合评语
  rationality_check   JSONB NOT NULL DEFAULT '{}'::jsonb,        -- 对照图纸/清单的工程合理性核查结果
  error_message       TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at        TIMESTAMPTZ
);

CREATE INDEX idx_bid_eval_project ON bid_evaluations (project_id, created_at DESC);
CREATE INDEX idx_bid_eval_variant ON bid_evaluations (variant_id);

-- 4. AI 模拟评标逐项得分明细表
CREATE TABLE bid_evaluation_items (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  evaluation_id       UUID NOT NULL REFERENCES bid_evaluations(id) ON DELETE CASCADE,
  sort_order          INTEGER NOT NULL DEFAULT 0,
  criterion_title     TEXT NOT NULL,                             -- 评分大项名称
  criterion_detail    TEXT NOT NULL DEFAULT '',                  -- 招标文件评分细则原文摘录
  max_score           NUMERIC(6,2) NOT NULL DEFAULT 0,           -- 满分权重
  awarded_score       NUMERIC(6,2) NOT NULL DEFAULT 0,           -- 模拟得分
  deduction_reasons   JSONB NOT NULL DEFAULT '[]'::jsonb,        -- 扣分理由数组 string[]
  improvement_tips    JSONB NOT NULL DEFAULT '[]'::jsonb,        -- 可落地的改稿建议 string[]
  matched_sections    JSONB NOT NULL DEFAULT '[]'::jsonb         -- 关联章节 [{sectionId, sectionTitle}]
);

CREATE INDEX idx_bid_eval_items_eval ON bid_evaluation_items (evaluation_id, sort_order);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS bid_evaluation_items;
DROP TABLE IF EXISTS bid_evaluations;
DROP TABLE IF EXISTS bid_plan_variants;
ALTER TABLE technical_plan_generation_config
  DROP COLUMN IF EXISTS target_pages,
  DROP COLUMN IF EXISTS service_tier,
  DROP COLUMN IF EXISTS bid_format_mode;
-- +goose StatementEnd
```

---

## 二、多方案版本管理（`internal/service/variant/`）

### 2.1 业务模型与工作流
为了控制初期算力成本，同时完整支持会议提出的“生成 5–10 份候选方案择优”：
1. **快照保存（Snapshot）**：用户每次完成一轮正文生成后，可一键保存为候选版本（如 `V1 · 黄金精编`），也可在启动新一轮生成前自动把当前版本存为快照。
2. **多策略克隆与批量生成（Clone & Generate）**：
   - 用户选择 `生成候选数量（1~5 份，上限可配至 10 份）` 及每份的差异策略（如：偏重工期保障 / 偏重重难点工艺 / 精简篇幅 / 白银极速 vs 黄金精编）。
   - 后端按顺序排队（复用 `taskrun` 队列，避免打爆大模型并发限额），逐份生成并自动落入 `bid_plan_variants`，前端通过 SSE 实时展示每份候选版本的生成进度。
3. **择优切换（Activate Variant）**：
   - 用户对比各候选版本的模拟评标总分与分项合理性后，点击 **「选定为最终投标版本」**，后端将对应 `variant.outline_snapshot` 与 `global_facts` 写回当前项目工作副本并标记 `is_active = true`，直接可用于导出最终 Word。

### 2.2 HTTP API 契约（挂在 `/api/variants/*`）

| 方法与路径 | 说明 | 请求体 / 返回要点 |
| :--- | :--- | :--- |
| `GET /api/variants/list` | 列出当前项目全部候选方案 | 返回 `items: VariantSummary[]`（含名称、档位、字数/页数、风险数、最近模拟总分、`isActive`） |
| `POST /api/variants/snapshot` | 将当前工作副本保存为一个候选版本 | `{ name, strategyNote }` → 返回新建 `VariantSummary` |
| `POST /api/variants/batch-generate` | 基于不同策略批量生成候选方案 | `{ count: 1..10, strategies: [{ name, serviceTier, focusPrompt, targetPages }] }` → 返回 `{ batchTaskId }`，通过 SSE 推送每份状态 |
| `POST /api/variants/:id/activate` | 选定某候选版本作为当前主投标版本 | 将快照还原到 `technical_plan` 工作副本，返回最新状态 |
| `DELETE /api/variants/:id` | 删除指定候选版本 | 至少保留当前工作副本不受影响 |

---

## 三、独立 AI 模拟评标引擎（`internal/service/evaluation/`）

### 3.1 评标执行流水线（4 步闭环，杜绝“拍脑袋打分”）

```mermaid
flowchart LR
    A["1. 提取评分标准\n从 bid_analysis.techRequirements\n结构化出评分细则与满分权重"] --> B["2. 标书内容索引\n按章节汇总正文摘要 +\n关键参数/图件清单 +\n一致性风险统计"]
    B --> C["3. 逐条独立评分\n按单条评分项分别调用 LLM\n强制引用正文证据与图纸/清单核对"]
    C --> D["4. 汇总与合理性核查\n校验总分 = 各分项之和\n生成扣分点与一键改稿建议"]
```

### 3.2 Prompt 与工程防幻觉规范
1. **输入强制三件套**：① 招标文件原文评分细则（含满分值与扣分标准）；② 本项目已提取的施工图纸/工程量清单要点；③ 对应候选标书的实际章节正文（超长章节先按小节提炼结构化事实清单 + 关键原文摘录）。
2. **输出严格 JSON Schema**（复用现有 JSON 校验与修复管线）：
   - 每条评分项必须返回 `awarded_score <= max_score`、`deduction_reasons`（至少说明为什么没拿满分）、`matched_sections`（必须命中真实存在的 `sectionId`）、`improvement_tips`（可直接作为“单节 AI 改写”的指令输入！）。
3. **独立性原则**：模拟评标独立调用评标 Prompt（扮演资深综合评分法评标专家），不共享生成阶段上下文，确保对多份候选版本（V1–V10）采用**完全同一套评分标准**公平打分。
4. **“评改联动”亮点**：在前端查看某条扣分建议时，提供 **「一键按评标建议优化对应章节」** 按钮，直接把 `improvement_tips` 填入现有 `section-adjustment` 接口，实现「评标 → 改稿 → 复评提分」闭环！

### 3.3 HTTP API 契约（挂在 `/api/evaluation/*`）

| 方法与路径 | 说明 | 请求体 / 返回要点 |
| :--- | :--- | :--- |
| `POST /api/evaluation/start` | 对当前工作副本或指定 `variantIds[]` 发起统一模拟评标 | `{ variantIds?: string[], includeCurrent?: boolean }` → 返回 `{ taskId, evaluationIds }` |
| `GET /api/evaluation/list` | 获取当前项目历史评标记录与多版本对比矩阵 | 返回 `evaluations: EvaluationSummary[]`（含最新按版本聚合的对比表） |
| `GET /api/evaluation/:id` | 获取单次模拟评标的完整逐项得分明细 | 返回 `evaluation` + `items[]` + `rationalityCheck` |
| `POST /api/evaluation/:id/apply-fix` | 采纳某条评标改进建议，触发对应小节 AI 修订 | `{ itemId, sectionId, customNote? }` → 复用 `section-adjustment` 启动任务 |

---

## 四、施工图纸与工程量清单解析增强（`internal/service/docparse/`）

对照会议纪要：“统一上传招标文件、图纸、清单及其他补充资料，系统自动识别文件格式，结合各类资料分析技术要求”。

### 4.1 现状缺口与升级方案
1. **自动资料角色分类（上传即打标，无需用户预分类）**：
   - 在 `technical_plan_meta.tender_files` JSONB 元素的元数据中新增 `docRole` 字段：
     - `tender`（招标文件主件）
     - `boq`（工程量清单：`.xls/.xlsx` 或标题含“清单/预算/工程量”）
     - `drawing`（施工图纸：`.png/.jpg/.webp` 或 PDF 扫描图/标题含“图纸/总平/施工图”）
     - `addendum`（补遗/答疑/澄清文件）
   - 允许用户在 Stage 1 文件胶囊上手动修改角色标签。
2. **图片类施工图纸多模态解析（新增 `docparse/drawing_vision.go`）**：
   - 扩展 `docparse.ToMarkdown` 支持 `.png` / `.jpg` / `.jpeg` / `.webp`（及纯扫描版 PDF 关键页转图）。
   - 调用已配置的多模态模型（复用 `settings` 的视觉/多模态配置），按固定工程提示词提取：
     - 图名、工程部位、主要尺寸/标高/里程桩号；
     - 关键结构形式、材料规格、标注说明；
     - 识别出的现场环境要素（周边道路、河道、高压线、既有管线、建筑物等）。
   - 输出规范 Markdown 存入资产并合入项目参考上下文，确保大纲和正文真正“看懂图纸”。
3. **复杂 Excel 工程量清单结构化摘要（升级 `docparse/spreadsheet.go`）**：
   - 现有 `spreadsheet.go` 直接平铺工作表，面对上千行清单极易超 Token 上限。
   - 升级策略：
     - 自动识别工作表目录（分部分项工程量清单、措施项目清单、主要材料设备表）；
     - 提取每个分部的**工程项名称、项目特征、计量单位、工程量、核心主材规格**，按工程量/关键性生成压缩版「工程量清单技术摘要 Markdown」（控制在合理 Token 预算内），同时保留完整原表供按需检索。
