# 03 · 施工图件编辑器与商业化后端闭环规范（Phase 2C + 2D）

> **目标**：分两部分交付会议纪要中剩余的两大核心拼图：  
> - **Phase 2C**：做出**真实可编辑、能自动渲染并嵌入导出 Word** 的施工进度计划（甘特图/网络图）与现场总平面布置图工作台；  
> - **Phase 2D**：打通**白银/黄金模型路由、工程师协助工单落库、成品邮箱交付、会员额度与付费解锁**商业化后端。

---

## 第一部分：施工图件编辑器规范（Phase 2C）

### 一、设计原则（务实可控、不依赖不稳定的纯 AI 画图）
会议纪要明确要求：
- 成稿需纳入**施工进度计划（网络图、甘特图）**和**现场平面布置图（结合二维地图/卫星底图）**；
- 图件生成后必须**允许人工修改**，并与正文工期数据保持一致；
- 暗标项目自动输出**黑白合规高对比图**。

因此采用**「结构化数据驱动 + 前端可视化微调 + 服务端高清渲染 + 资产自动绑定章节导出」**架构，100% 复用现有的 `sidecars/render`（Chromium 无头高清渲染）、`artifact` 资产库与 `export/openxml` 插图管线。

### 二、数据存储设计（`00034_engineering_charts.sql`）

```sql
-- +goose Up
-- +goose StatementBegin

CREATE TABLE project_engineering_charts (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id      UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  tenant_id       UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  chart_type      TEXT NOT NULL,                             -- 'schedule_gantt' | 'schedule_network' | 'site_layout'
  title           TEXT NOT NULL,                             -- 图件标题（同时作为 Word 图注）
  section_id      TEXT NOT NULL DEFAULT '',                  -- 绑定的目录小节 ID（导出时自动嵌入该节）
  grayscale       BOOLEAN NOT NULL DEFAULT false,            -- true 时输出暗标黑白高对比图
  spec_json       JSONB NOT NULL DEFAULT '{}'::jsonb,        -- 结构化工序数据或底图+标注矢量数据
  rendered_asset  UUID REFERENCES assets(id) ON DELETE SET NULL, -- 渲染后的高清 PNG 资产
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_eng_charts_project ON project_engineering_charts (project_id, chart_type);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS project_engineering_charts;
-- +goose StatementEnd
```

### 三、模块 1：施工进度计划编辑器（甘特图 + 双代号网络图）

#### 3.1 数据模型（`spec_json`）
```json
{
  "totalDurationDays": 180,
  "startDate": "2026-03-01",
  "viewMode": "both",
  "tasks": [
    { "id": "T1", "code": "A", "name": "施工准备与场地移交", "duration": 15, "predecessors": [], "group": "准备阶段" },
    { "id": "T2", "code": "B", "name": "主线土方与路基工程", "duration": 65, "predecessors": ["T1"], "group": "主体工程" },
    { "id": "T3", "code": "C", "name": "跨河道桥涵及管网施工", "duration": 75, "predecessors": ["T1"], "group": "主体工程" },
    { "id": "T4", "code": "D", "name": "路面铺装与交通导改恢复", "duration": 50, "predecessors": ["T2", "T3"], "group": "路面工程" },
    { "id": "T5", "code": "E", "name": "竣工验收与资料归档", "duration": 20, "predecessors": ["T4"], "group": "收尾验收" }
  ]
}
```

#### 3.2 核心功能
1. **一键 AI 生成初始工序表**：根据本项目「招标工期（全局事实）+ 工程量清单 + 大纲主要分部」，调用 LLM 自动生成合理的 8–20 条施工工序及紧前关系，确保总工期严格等于全局锁定的合同工期。
2. **前端可视化编辑与自动 CPM 计算**：
   - 左侧表格编辑：增删工序、改名称、改持续天数、勾选紧前工序。
   - 实时计算最早开始/结束（ES/EF）、最晚开始/结束（LS/LF）、总时差（TF）并自动高亮**关键线路（Critical Path）**。
   - 右侧支持一键切换预览 **「横道甘特图」** 与 **「双代号网络图（SVG）」**；切换「暗标黑白模式」即时以纯黑/深灰/虚线呈现。
3. **高清渲染与 Word 自动嵌入**：
   - 点击「保存并嵌入标书」→ 调用 `POST /api/charts/:id/render` → 服务端用 Chromium 渲染 2x 高清 PNG（横向宽幅适配 A4 宽度）写入 `assets` → 绑定到 `section_id`（默认自动匹配「施工进度计划」章节），Word 导出时自动按图注排版插入！

### 四、模块 2：现场总平面布置图工作台（底图 + 矢量图元标注）

#### 4.1 选型说明
- 国内访问谷歌地图不稳定且有合规风险，优先采用 **「本地底图上传（地形图/总平图 PDF/高德或天地图卫星截屏）+ 在线矢量图元画布」**，零外部地图 Key 强依赖、100% 稳定可用，且预留高德/天地图静态底图抓取扩展口。

#### 4.2 画布核心能力（`SiteLayoutEditor.tsx`）
1. **底图层**：上传项目地形图/卫星图作为底图，支持缩放、裁剪、透明度调节（暗标自动灰度去色+增强对比度）。
2. **标准工程施工图元库（点击/拖拽放置，支持缩放、旋转与文字修改）**：
   - 设施类：`项目部/临建办公区`、`材料加工区`、`材料堆场`、`钢筋棚`、`洗车槽/沉淀池`、`配电房`、`主出入口`；
   - 机械类：`塔吊（含覆盖半径圆）`、`施工电梯`、`混凝土泵车`；
   - 线条与区域类：`施工围挡线`、`临时便道`、`交通导改流向箭头`、`红线/用地边界`；
   - 风险警示类：`高压线安全警示区`、`河道/防汛警戒线`、`既有地下管线标注`。
3. **自动图例与指北针**：画布右下角自动根据已放置图元生成规范工程图例与指北针，一键导出高清 PNG 绑定到「施工总平面布置」章节并随 DOCX 导出。

### 五、图件 HTTP API 契约（`/api/charts/*`）

| 方法与路径 | 说明 |
| :--- | :--- |
| `GET /api/charts/list` | 列出当前项目全部施工图件（含缩略图 URL 与绑定章节） |
| `POST /api/charts/ai-init-schedule` | 根据招标工期与大纲一键 AI 初始化施工工序列表 |
| `POST /api/charts/save` | 创建或更新图件 `spec_json`、标题、绑定章节与黑白开关 |
| `POST /api/charts/:id/render` | 渲染高清 PNG 并写入资产库（同时支持前端上传画布 PNG 落库） |
| `DELETE /api/charts/:id` | 删除指定图件 |

---

## 第二部分：商业化与运营后端闭环规范（Phase 2D）

### 一、数据库设计（`00035_commercial_and_orders.sql`）

```sql
-- +goose Up
-- +goose StatementBegin

-- 1. 租户商业化配置与额度台账
CREATE TABLE tenant_commercial_config (
  tenant_id           UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
  plan_tier           TEXT NOT NULL DEFAULT 'trial',           -- trial | silver | gold | enterprise
  credits_balance     INTEGER NOT NULL DEFAULT 20,             -- 剩余可用标书生成额度（点数）
  require_unlock_pay  BOOLEAN NOT NULL DEFAULT false,          -- true 时开启“试看+付费解密下载”
  tier_model_routing  JSONB NOT NULL DEFAULT '{}'::jsonb,      -- {"silver":{"profileId":"..."},"gold":{"profileId":"..."}}
  smtp_config_enc     BYTEA,                                   -- 加密存储的 SMTP 邮件发送配置
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 2. 工程师 / 投标师协助工单表
CREATE TABLE engineer_assist_orders (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
  user_id             UUID REFERENCES users(id) ON DELETE SET NULL,
  service_type        TEXT NOT NULL,                           -- 'outline' | 'refine' | 'turnkey'
  contact_info        TEXT NOT NULL,                           -- 手机或邮箱
  requirement_note    TEXT NOT NULL DEFAULT '',
  status              TEXT NOT NULL DEFAULT 'pending',         -- pending | assigned | in_progress | delivered | closed
  assigned_engineer   TEXT NOT NULL DEFAULT '',
  delivery_email      TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_assist_orders_tenant ON engineer_assist_orders (tenant_id, created_at DESC);

-- 3. 成品邮件交付记录表
CREATE TABLE email_delivery_logs (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  project_id          UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  asset_id            UUID REFERENCES assets(id) ON DELETE SET NULL,
  recipient_email     TEXT NOT NULL,
  status              TEXT NOT NULL DEFAULT 'queued',          -- queued | sent | failed
  error_message       TEXT NOT NULL DEFAULT '',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  sent_at             TIMESTAMPTZ
);

-- 4. 额度流水记录表
CREATE TABLE credit_transactions (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id           UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  user_id             UUID REFERENCES users(id) ON DELETE SET NULL,
  project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
  delta               INTEGER NOT NULL,                        -- 正数充值，负数消耗
  reason              TEXT NOT NULL,                           -- 'recharge' | 'generate_silver' | 'generate_gold' | 'unlock_export'
  balance_after       INTEGER NOT NULL,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS credit_transactions;
DROP TABLE IF EXISTS email_delivery_logs;
DROP TABLE IF EXISTS engineer_assist_orders;
DROP TABLE IF EXISTS tenant_commercial_config;
-- +goose StatementEnd
```

### 二、核心商业化接口与流转逻辑

1. **白银极速 / 黄金精编模型路由（真实生效）**
   - 管理员在「设置 → 文本模型」页增加 **「服务档位模型映射」**：分别为 `白银极速版`（例如绑定 DeepSeek 等高速低成本模型）与 `黄金精编版`（例如绑定旗舰海外/高能力模型）指定对应的 `text_model_profile_id`。
   - 启动大纲/正文/评标任务时，后端读取项目 `service_tier` → 查找 `tier_model_routing` → 动态路由至对应模型组（未配置时优雅回落至工作区默认模型）。
2. **工程师协助工单（`/api/commercial/assist-orders`）**
   - 普通用户提交协助需求 → 写入 `engineer_assist_orders`；
   - 管理员在「设置 → 服务工单」可查看全部工单列表、指派工程师、更新状态（`待受理 → 处理中 → 已交付`）。
3. **成品邮箱交付（`/api/commercial/deliver-email`）**
   - 管理员配置 SMTP 发信参数（密码加密存储于 `smtp_config_enc`）。
   - 用户在导出完成后点击「发送成品至邮箱」，后端将最新导出的 DOCX 附件（或带过期时间的下载链接，大文件自动切链接）发送至指定邮箱，并记录 `email_delivery_logs`。
4. **会员额度与付费解锁（`/api/commercial/account`、`/api/commercial/unlock-export`）**
   - 试用阶段默认 `require_unlock_pay = false`（不阻塞试用）；
   - 正式商业化开启后，未解锁项目的 Word 导出仅开放前 N 页在线 PDF 预览，用户完成充值/扣减额度后立即解锁完整无水印 DOCX 下载。
