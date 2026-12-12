# milobid v2 深度重构设计文档与开发指南

> **基线状态**：已完成第一阶段视觉与品牌壳层重构（`milobid` 品牌落地、方案三清透现代蓝灰视觉、登录页、工程项目入口、扁平导航、商业化交互入口）。  
> **本套文档目标**：依据会议纪要《标书项目1130》的业务诉求，明确接下来**从“外壳换肤”迈向“流程真重构 + 核心工程能力真落地 + 商业化真闭环”**的完整设计规范与分阶段开发计划，供研发团队直接照图开发与验收。

---

## 当前工程流程

「工程项目」从显式新建工程开始，按上传主招标文件、确认评分办法与废标项、确认工程事实的顺序开放。底料完成后进入三阶段标书编制。补遗触发底料与文稿复核，已有大纲和正文继续保留。当前界面、入口和验证范围见 [开发交接](../../开发交接.md#产品现状)，项目及文稿的状态契约见 [开发规范](../../AGENTS.md#工程项目与标书编制)。

## 一、初版阶段交付记录

| 维度 | 当前状态（已完成 UI 壳层） | milobid v2 目标形态（本套文档覆盖） | 对应阶段 |
| :--- | :--- | :--- | :--- |
| **前置资料与编制配置** | **M1（Phase 2A）已落地**：立项与资料投喂一页合流 + 4 张高频配置卡 + 720px 高级偏好抽屉 + 后端配置列持久化 | **立项与资料投喂一页合流**：统一上传 + 4 张可视化卡片（明暗标一键联动、技术标/商务标开关、目标页数↔字数换算、白银/黄金档位）+「高级偏好」抽屉 | **Phase 2A ✅** |
| **评分大纲与版式控制** | **M1（Phase 2A）已落地**：Stage 2 评分点权重表与工程指标锁定 + Stage 3 评分覆盖雷达、单章 AI 拆 3–10 子目、右侧版式实时预览与强 CTA | **评分点驱动大纲**：左侧评分点权重与覆盖率矩阵、按评分点拆 3–10 条子目、右侧所见即所得明/暗标实时版式预览与强 CTA | **Phase 2A ✅** |
| **篇幅控制与成稿校对** | **M1（Phase 2A）已落地**：全局阶段进度横幅 + 按目标页数一键精简/调整弹窗 + Stage 5 高/中/低风险定位修复、合规快检与交付中心 | 支持**按目标页数控制与成稿一键精简（如 100 页 → 42 页）**；正文与质检收口，高/中/低风险点击定位修订 | **Phase 2A ✅** |
| **AI 模拟评标** | **M2（Phase 2B）已落地**：独立 AI 模拟评标引擎（`internal/service/evaluation/` + `/api/evaluation/*`），按真实评分细则、图纸与清单逐条打分、输出扣分原因/提分建议并支持一键按建议修订对应小节 | **真 · AI 模拟评标引擎**：Go 后端按本项目招标评分办法逐条给真实正文打分、输出扣分理由与修改建议并落库 | **Phase 2B ✅** |
| **多方案生成与择优** | **M2（Phase 2B）已落地**：候选方案版本快照与最多 10 套多策略串行批量生成（`internal/service/variant/` + `/api/variants/*`），横向评分对比矩阵与一键设为主投标版本 + Stage 5 交付中心联动 | **多方案版本快照（支持 5–10 份候选版）**：支持同项目多策略生成、统一送评标引擎横向打分择优、一键设为主投标版 | **Phase 2B ✅** |
| **工程图纸与清单解析** | **M2（Phase 2B）已落地**：`docparse` 支持 `.png/.jpg/.webp` 施工图纸多模态要点提取（含扫描件 PDF 与 tesseract 降级）+ 多 Sheet Excel 工程量清单结构化摘要 + Stage 1 `docRole` 手动覆盖 | 扩展 `docparse` 支持 `.png/.jpg/.webp` **多模态图纸要点提取** + 优化多 Sheet Excel **工程量清单结构化摘要** | **Phase 2B ✅** |
| **施工进度图 & 平面布置图** | **M3（Phase 2C）已落地**：`00035_engineering_charts.sql` + `internal/service/charts/` + `/api/charts/*`（CRUD/AI 初始化工序/Chromium 2x 高清渲染入资产库）；`ScheduleChartEditor.tsx`（工序编辑+CPM关键线路+甘特图/双代号网络图 SVG+暗标黑白）与 `SiteLayoutEditor.tsx`（底图上传调色+17类图元拖拽缩放旋转+自动图例指北针）；`export`/`openxml` 自动按图注与 A4 适配宽度嵌入导出 DOCX 与 PDF 预览 | **真 · 可编辑图件工具**：甘特图/网络图编辑器 + 底图拖拽标注平面图工作台，高清渲染（暗标自动黑白）并**嵌入导出 Word** | **Phase 2C ✅** |
| **商业化与运营支撑** | **M4（Phase 2D）已落地并持续升级**：`00036_commercial_and_orders.sql` + `internal/service/commercial/`（额度台账/工单/SMTP 加密发信/前 5 页试看解锁）+ `internal/http/handler/commercial.go`（`/api/commercial/*`）；随后通过 `00037_model_presets_default.sql` 与 `tier_routing.go` 将硬编码白银/黄金档位升级为**最多 20 条管理员自定义加密模型预设**；前端 `SettingsPage.tsx`、`CommercialOperationsPanel.tsx`、`CommercialDialogs.tsx` 全链路打通 | **真 · 商业化后端**：灵活模型预设路由（兼容历史档位）、工程师协助工单落库与后台流转、SMTP 成品邮件交付、额度与解锁控制 | **Phase 2D ✅** |
| **一项目多方案 / 多文本与交互收敛** | **M4 后增量已落地**：`00038_bid_documents.sql` + `internal/service/document/`（`/api/documents/*` + `X-Document-Id` 作用域），单项目支持 6 类文档并行管理与主方案设定；`DashboardPage` 升级为项目与多文档总控台；落地 [`UI_DESIGN_SYSTEM.md`](../UI_DESIGN_SYSTEM.md) 统一 `AppSelect`/`AppInput` 等控件；下线 `dual-layer-pdf`/`wordconvert` 与独立 `AssetsPage`；支持 Agent 待确认问题弹窗最小化与中断态同步 | **多文稿工程工作区 + 统一 SaaS 交互规范**：支持一项目多方案/多文本隔离编排与一致的表单控件体系 | **增量演进 ✅** |

---

## 二、文档目录与阅读顺序

以下按初版里程碑保留设计与交付记录。实现当前的工程准备和标书编制时，以本页的当前流程及开发规范为准。

1. **[01-product-ux-spec.md](./01-product-ux-spec.md)** — **产品形态与核心编标流深度重构规范（Phase 2A）**
   - 保留初版五阶段交互设计，以及明暗标联动、篇幅控制、评分大纲与版式预览的设计依据。
2. **[02-ai-evaluation-and-variants-spec.md](./02-ai-evaluation-and-variants-spec.md)** — **AI 模拟评标引擎、多方案择优与图纸/清单解析规范（Phase 2B）**
   - 给出 PostgreSQL Migration（实际落库编号为 `00034_bid_variants_and_evaluation.sql`）、Go Service/Handler 模块结构、完整 HTTP API 与 SSE 事件契约、评标防幻觉 Prompt 规范，以及图纸多模态与清单 Excel 解析增强设计。
3. **[03-engineering-charts-and-commercial-spec.md](./03-engineering-charts-and-commercial-spec.md)** — **施工图件编辑器与商业化后端闭环规范（Phase 2C + 2D）**
   - 定义施工进度计划（甘特图/双代号网络图 CPM 计算与渲染）和现场总平面布置图（底图+矢量图元标注）的数据结构与 Word 嵌入链路（实际迁移 `00035_engineering_charts.sql`）；同时定义商业化数据库 Migration（实际迁移 `00036_commercial_and_orders.sql`）、协助工单、邮件交付与会员额度接口。后续已通过 `00037_model_presets_default.sql` 将固定白银/黄金路由升级为最多 20 条可配模型预设，并通过 `00038_bid_documents.sql` 将单项目扩展为 6 类多方案/多文本模型。
4. **[04-development-plan.md](./04-development-plan.md)** — **分阶段开发计划、任务拆解与验收准出标准**
   - 将全部改造拆分为 **M1（2A）→ M2（2B）→ M3（2C）→ M4（2D）** 四个里程碑与具体开发任务（Task ID、文件落点、依赖关系、单测与实机验收清单），对齐会议纪要“肖总首轮试用 → 第二人盲测 → 修复上线”的发布门禁。

---

## 三、开发总原则（铁律）

1. **零回归兼容**：所有新表与新接口采用增量迁移（`00033_` 起），保留现有 `technical_plan`、`outline`、`content`、`export`、`duplicate`、`rejection`、`blind` 全链路可用，不破坏已有老项目数据。
2. **前后端枚举单一事实源**：所有状态值、步骤值、风险等级、档位标识均以文档与 Go 常量为准，并在 TS 类型中写明对应注释，杜绝前后端枚举漂移。
3. **先跑通真业务，再堆商业运营**：优先保证 **Phase 2A + 2B** 让工程人员能顺畅跑完一单高分技术标并得到真实模拟评分，再依次交付 **2C 图件** 和 **2D 商业化**。
4. **成本与体验兼顾**：AI 模拟评标与多方案生成默认支持“按章节摘要+关键证据”分层送审与并发限流，前端清晰展示预计 Token/耗时，防止失控消耗。
