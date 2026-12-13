# AGENTS.md

本文档是 **MiloBid — AI 标书制作平台（纯 Web 架构）** 的开发规范与架构指南。修改前后端代码前，请先通读本文档与 [`docs/UI_DESIGN_SYSTEM.md`](docs/UI_DESIGN_SYSTEM.md)。

## 目录结构与职责
- `client/`：React 19 + TypeScript + Vite（`vite.web.config.ts`）Web 工作台前端。
  - `client/src/`：页面、组件与 Web Bridge 适配层。
  - `client/shared/`：纯 JS/MJS 共享逻辑与模板资源（页眉页脚 SVG 与版式计算 `chrome/`、配图布局 `imageLayout/`、字数统计 `utils/wordCount.cjs`、正文 HTML 模板 `resources/正文模板.html`、排版测量入口 `webWordLayout.mjs`）。
  - `client/assets/` 与 `client/public/`：MiloBid 品牌 Logo、配图示例、模板预览图与 Favicon 等静态资源。
  - `client/scripts/build-web-layout.mjs`：将 `shared/webWordLayout.mjs` 打包供 Render Sidecar 使用。
- `milobid-web/`：Go 后端 API 服务（Echo + PostgreSQL 17 + Goose Migrations + sqlc）。
  - `milobid-web/sidecars/agent/`：Node Pi Agent Sidecar（负责大模型流式对话、工具调用、阶段校验回调，并在 `desktop/` 中内置暗标预设抽取与复核模块）。
  - `milobid-web/sidecars/render/`：Node Chromium 渲染 Sidecar（负责 Mermaid、HTML 配图、施工图件高清渲染与 Word 排版测量）。
  - `milobid-web/deploy/`：Docker Compose、多阶段 Dockerfile 与生产发布脚本。
- `openxmlhelper/`：.NET C# OpenXmlHelper 进程（Go 通过 stdio 调用，负责 DOCX 拼装、商务底稿编辑、施工图件嵌入与暗标程序修复）。
- `docs/`：
  - [`docs/UI_DESIGN_SYSTEM.md`](docs/UI_DESIGN_SYSTEM.md)：Web 前端视觉与表单组件强制规范。
  - [`docs/milobid-v2/README.md`](docs/milobid-v2/README.md)：MiloBid v2 产品重构、AI 评标、施工图件与商业化闭环规范及落地状态。
- [`开发交接.md`](开发交接.md)：本地启动、源码地图与部署交接文档。

## Web 前端开发规范（`client/`）
- **开发与构建命令**（在 `client/` 下执行）：
  - 安装依赖：`npm ci --ignore-scripts --no-audit --no-fund && ./node_modules/.bin/patch-package --error-on-fail --error-on-warn`
  - 热更新调试：`API_TARGET=http://127.0.0.1:18452 PUBLIC_HOST=127.0.0.1 PUBLIC_PORT=5173 npm run dev`
  - 类型与生产构建验证：`npm run build`（等价 `tsc --noEmit && vite build --config vite.web.config.ts`）
  - 排版测量脚本验证：`node scripts/build-web-layout.mjs /tmp/milobid-word-layout.js`
- **入口与上下文作用域**：
  - 入口链：`src/main.tsx` -> `AuthGate`（`LoginPage`）-> `App` -> `AppShell` -> `AppRouter`。
  - 全部后端请求通过 `src/shared/bridge/web.ts` 适配为 `window.milobid.*` -> `/api/*` 与 SSE，自动附带 `Authorization`、`X-Project-Id` 与 `X-Document-Id`；修改接口契约时同步 `src/shared/types/ipc.ts`、`src/shared/bridge/web.ts` 与 `src/shared/bridge/mock.ts`。
  - `AppRouter` 对 `TechnicalPlanHome` 使用 `key="${projectKey}:${documentId || 'default'}"`，切换项目或项目内文档/方案时自动重置页面状态。
- **菜单与功能模块**：
  - 当前一级/二级菜单（`src/app/menuConfig.ts`）：
    - `dashboard`（工程项目）。左侧菜单和面包屑共用 `menuConfig.ts` 的 `PROJECTS_LABEL`，浏览器标题为「工程项目 | MiloBid」。
    - `bid-generation` 下有 `technical-plan`（标书编制工作台）与 `feasibility-report`（可行性研究报告 Beta）。
    - `template-settings`（排版模板中心）
    - `knowledge-base`：`document-knowledge-base`（文档知识库）、`credential-library`（企业资信库）、`image-knowledge-base`（暂不可用占位）
    - `bid-check`：`ai-evaluation`（AI 模拟评标与多方案择优）、`duplicate-check`（标书查重）、`rejection-check`（废标项检查）、`blind-check`（暗标合规检查）
    - `settings`（仅管理员/所有者可见：模型与预设配置、解析器、商业化与服务工单管理、存储与关于）及开发者模式 `developer-*` 测试页。
  - 新增菜单页面须同步 `src/shared/types/navigation.ts`、`src/app/menuConfig.ts`、`src/app/AppRouter.tsx` 与 `src/components/Sidebar.tsx`。
  - **已移除模块**：独立产物库页（`AssetsPage`）和 Word 批量转换/双层 PDF（`dual-layer-pdf` / `wordconvert`）已彻底移除，不得恢复或新增引用。
- **UI 设计规范红线（必守）**：
  - 严格遵循 [`docs/UI_DESIGN_SYSTEM.md`](docs/UI_DESIGN_SYSTEM.md)（Linear / Stripe 清透现代蓝灰风格，Tokens 定义在 `src/styles/tokens.css` 与 `src/styles/milobid-theme.css`）。
  - **零原生 `<select>`**：严禁在任何页面或弹窗中新增原生 `<select>`，统一使用 `shared/ui` 的 `AppSelect`。
  - 表单控件统一使用 `AppInput`、`AppTextarea`、`AppField`、`InputWithAction`、`AppSwitch`、`AppDialog`、`useToast`、`EmptyState`、`ProgressBar`、`FloatingToolbar` 与 `--yb-control-*` 变量，禁止硬编码旧版散落色值。
  - `MarkdownRenderer` 渲染 AI、Agent 或不可信内容时必须显式传 `allowRawHtml={false}`。
  - `AgentQuestionDialogProvider` 支持最小化为悬浮胶囊并同步后端最新待答状态。

## 工程项目与标书编制

- 空工作区从「新建工程项目」开始。`POST /api/projects/current` 在没有工程时返回 `data: null`。`/api/documents` 的列表接口在没有文稿时返回空列表。由用户发起工程与文稿创建，已有工程和文稿沿用其保存进度。
- `DashboardPage` 与 `ProjectFoundationPanel` 按「上传并解析主招标文件 → 核对并确认评分办法与废标项 → 确认工程事实底账」开放操作，默认展开当前步骤。待投标范围和评分核对完成后开放底账，底料确认后突出「开始编制」或「继续编制」。
- 标书编制保留「大纲与版式 → 正文与施工图件 → 质检与交付」三个阶段。旧的 `step` 仍用于读取历史项目，大纲生成前由 Go 校验当前标段的已确认底料。
- `internal/service/project_foundation.go` 管理按标段存储的共享底料与版本。`POST /api/technical-plan/save-project-foundation` 使用 `confirmAnalysis` 提交评分核对，使用 `confirm` 提交底账确认。保存时校验客户端提交的版本。
- 文稿快照保存各方案的编写口径和底料引用版本。大纲保存成功后记录引用版本。补遗或资料变更使旧底料确认失效，并提示复核受影响的方案。保留已有大纲、正文和任务记录，复核完成后可通过 `POST /api/technical-plan/review-project-foundation` 更新该方案的引用版本。

## Go 后端开发规范（`milobid-web/`）
- **路由与鉴权**：
  - 路由装配在 `internal/http/server/router.go`；CORS 放行 `X-Project-Id`、`X-Document-Id` 并暴露 `X-Preview-Truncated`、`X-Preview-Limit`、`X-Preview-Total-Pages` 等预览响应头。
  - 每个账号独占一个工作区。登录按邮箱定位账号。受保护的业务路由依次经过 `Auth`、`ProjectScope` 和 `WorkspaceScope`，核对账号、工作区、角色以及 `X-Project-Id` 和 `X-Document-Id` 的归属。请求体中的资源 ID 也要在业务查询中按工作区过滤。
  - 工作区设置、模型预设、商业化配置、充值与协助工单管理接口必须挂 `middleware.RequireAdministrator`。管理权限仅在本工作区有效。
- **数据库与增量迁移**：
  - 所有表结构变更通过 `internal/db/migrations/` 下的 Goose SQL 迁移顺序追加（当前最新 `00040_personal_workspaces.sql`），保持向上兼容旧项目数据并配套 Down 脚本。
  - 核心新增表与列：
    - `00033_technical_plan_v2_config.sql`：`technical_plan_generation_config` 新增 `bid_format_mode`、`service_tier`、`target_pages`。
    - `00034_bid_variants_and_evaluation.sql`：`bid_plan_variants`、`bid_evaluations`、`bid_evaluation_items`。
    - `00035_engineering_charts.sql`：`project_engineering_charts`（施工进度计划图 & 现场总平面布置图）。
    - `00036_commercial_and_orders.sql`：租户商业化配置、积分/额度流水、工程师协助工单与 SMTP 邮件交付记录。
    - `00037_model_presets_default.sql`：`service_tier` 默认值改为 `''`（跟随工作区默认模型或选中管理员模型预设 ID）。
    - `00038_bid_documents.sql`：`bid_documents` 主表（支持 6 类项目内文档：`technical_plan` / `business_response` / `special_scheme` / `feasibility_report` / `clarification` / `custom_text`），并将 `document_id` / `active_document_id` 下沉至大纲、正文、配置、任务、图件、资产和评标表。
    - `00039_check_project_files.sql` 为废标项检查保存关联的投标文件 ID。
    - `00040_personal_workspaces.sql` 拆分共享工作区，约束登录邮箱全局唯一、每个工作区最多一个账号。参见[独立工作区回归](开发交接.md#独立工作区回归)。
- **核心业务服务（`internal/service/`）**：
  - `document/`（`/api/documents/*`）：一项目多方案/多文本 CRUD、克隆、激活切换、主方案设定与摘要统计。
  - `variant/`（`/api/variants/*`）：多方案快照、批量策略生成（上限 10 份）与激活择优。
  - `evaluation/`（`/api/evaluation/*`）：按真实招标评分细则逐条打分、启动时自动恢复僵死任务（`RecoverStale`）、一键按建议修订对应小节。
  - `charts/`（`/api/charts/*`）：AI 初始化工序、CPM 关键线路计算、甘特图/双代号网络图与底图矢量平面图渲染（支持暗标灰度转换）、导出时经 `openxml/engineering_figure.go` 自动嵌入 DOCX 与 PDF 预览。
  - `commercial/`（`/api/commercial/*`）：额度台账、前 5 页试看截断与付费解锁导出、工程师协助工单流转、加密 SMTP 成品发信（超 15 MiB 自动切换 72 小时签名下载链接）。
  - `settings/tier_routing.go`：支持管理员配置最多 20 条文本模型预设（`ModelPreset`），真实 API Key 加密存入 `tenant_secrets.text_model_profile_keys["preset:"+ID]`，绝不落盘至明文 JSONB；向下兼容历史 `silver`/`gold` 结构。
  - `docparse/`：`drawing_vision.go` 支持施工图纸与扫描件多模态工程要点提取（≤20 MB PNG/JPG/WebP/GIF，BMP 自动转 PNG，支持 tesseract 降级）；`spreadsheet_boq.go` 支持大体积或多 Sheet Excel 工程量清单结构化摘要提炼。
  - `agent/`：支持长篇分批写作校验、流式事件归一化、一致性审计与标书检查的可恢复流错误/空回复重试，以及 `ask_user` 中断态透传（`sidecars/agent/src/index.mjs`）。
- **业务不变式**：
  - 技术方案目录节点使用稳定 UUID；`saveOutline()` 严格遵循 `replace` / `edit` / `delete` / `add-*` / `sort` 清理协议。
  - 所有长耗时 AI 任务必须持久化到任务表，支持页面刷新恢复与断点续跑。
  - 修改 Word 导出或图件嵌入时，必须保证 DOCX 结构完整、A4 PDF 分页预览正常且暗标图件保持黑白。

## 聚焦验证与交付检查
- 前端类型与构建：
  ```sh
  cd client && npm run build
  ```
- Go 后端全量单测：
  ```sh
  cd milobid-web && go test -mod=readonly -p 2 ./...
  ```
- 端到端冒烟（隔离 Docker Compose）：
  ```sh
  sh milobid-web/scripts/acceptance/run.sh "$PWD" /dev/null /tmp/milobid-smoke all --parse-only
  ```
- 工程流程改动应覆盖空工作区、评分确认门槛、已有项目续做、方案口径隔离及补遗保留稿件。数据库回归与本轮验证范围见 [开发交接](开发交接.md#验证与发布)。
- UI 改动提交前，必须完成 [`docs/UI_DESIGN_SYSTEM.md`](docs/UI_DESIGN_SYSTEM.md) 第 4 节自查清单（零 `<select>`、无散落硬编码色值、弹窗浮层不被裁切）。
- 涉及权限、密钥或商业化配置变更时，同时验证前端角色可见性与后端中间件/接口拦截。

## 代码修改后的本地服务更新

- 每次完成会影响运行的代码、静态资源、依赖或配置修改并通过对应验证后，交付前必须主动更新本地 `milobid-dev` 的 `api` 和 `web`。即使本次只改一端，也执行前后端更新和健康检查，无需等待用户另行要求重启。
- 按 [代码修改后更新本地服务](开发交接.md#代码修改后更新本地服务) 执行。先构建，再替换 `api` 和 `web` 容器，沿用现有开发数据库和存储卷。验证本地工作台和 Go API 均可用。若 Vite 已在运行，同时检查热更新入口和 API 代理。
- 更新范围是本地开发服务。纯文档修改无需更新服务。构建、启动或健康检查失败时，先排查并重试，交付时如实说明服务状态和失败原因。

## 必须遵守的原则
- 尽量保持整体编码风格统一；前端组件和样式优先封装、复用现有实现。
- 当出现功能异常时，不要猜原因；先真实排查代码和复现链路，精准定位后再修复。
- 涉及鉴权、租户隔离、管理员权限、密钥加密与商业化解锁的接口必须在 Go 后端严格校验。
- 严格遵守用户命令，额外想法仅在方案讨论阶段提出；执行阶段不擅自扩范围。
