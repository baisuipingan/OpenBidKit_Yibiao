# 04 · milobid v2 分阶段开发计划与验收清单

> 本文记录初版设计与里程碑。当前「工程项目」准备顺序和三阶段编制入口见 [当前工程流程](README.md#当前工程流程)。

> **当前进度**：M1（Phase 2A）、M2（Phase 2B）、M3（Phase 2C）、M4（Phase 2D）均已落地，并在 M4 后进一步完成了 `00037_model_presets_default.sql`（灵活多模型预设替代固定白银/黄金默认档位）、`00038_bid_documents.sql`（一项目多方案/多文本 `bid_documents`）以及 [`UI_DESIGN_SYSTEM.md`](../UI_DESIGN_SYSTEM.md) 全站控件规范化。详细现状请见 [`README.md`](./README.md) 与 [`开发交接.md`](../../开发交接.md)。（注：下文初版任务表中的迁移编号已按 `00033` 技术标配置、`00034` 变体与评标、`00035` 施工图件、`00036` 商业化、`00037` 模型预设、`00038` 多文档顺序落库。）
>
> **实施策略**：严格按照会议纪要《标书项目1130》“核心流程跑通 → 样稿与专家检验 → 肖总首轮试用 → 第二人盲测 → 修完问题后上线推广”的节奏，拆分为 **4 个里程碑（M1–M4）**、**18 个可执行研发任务**，每个里程碑独立可编译、可演示、可验收。

---

## 一、里程碑总览

```mermaid
flowchart LR
    M1["M1 · Phase 2A\n核心编标流真重构\n5 阶段向导 + 明暗标联动\n评分大纲预览 + 按页删减"] --> M2["M2 · Phase 2B\n真 AI 模拟评标\n多方案版本择优\n图纸/清单解析增强"]
    M2 --> G1{"里程碑验收门禁\n肖总首轮实单试用\n+ 专家样稿检验"}
    G1 --> M3["M3 · Phase 2C\n施工进度计划编辑器\n现场总平面布置图\n高清渲染嵌入 Word"]
    M3 --> M4["M4 · Phase 2D\n白银/黄金模型路由\n协助工单 + 邮件交付\n会员额度与解锁开关"]
    M4 --> G2{"上线前门禁\n第二人盲测通过\n+ 缺陷清零"}
```

---

## 二、详细开发任务拆解

### 里程碑 M1（Phase 2A）：核心编标流深度交互重构
> **目标**：让不熟悉投标的用户也能顺畅跑通整单技术标，彻底摆脱“7 页签填表 + 找不到大纲入口 + 看不到进度”的旧体验。

| 任务 ID | 任务名称 | 涉及模块 / 文件 | 交付与验证标准 |
| :--- | :--- | :--- | :--- |
| **T1.1** | 后端扩展生成配置字段（明暗标、服务档位、目标页数） | `web/milobid-web/internal/db/migrations/00033_*.sql`（配置列）、`internal/service/technical_plan*.go`、`internal/http/handler/technical_plan.go` | `load-state` 与 `save-config` 正常持久化 `bidFormatMode`、`serviceTier`、`targetPages`，旧项目默认回落兼容 |
| **T1.2** | Stage 1 合流重构：统一上传 + 4 张高频卡 + 高级偏好抽屉 | `DocumentAnalysisPage.tsx`、新增 `QuickSetupCards.tsx`、`AdvancedSettingsDrawer.tsx` | 同页完成上传、明/暗标一键联动、商务开关、目标页数↔字数双向换算、档位选择；高级抽屉完整保留原 7 页签能力 |
| **T1.3** | Stage 2 整合：结构化评分点权重表 + 关键工程指标锁定卡 | `BidAnalysisPage.tsx`、`GlobalFactsPage.tsx`、新增 `AnalysisAndFactsStage.tsx` | 解析完成后展示评分大项与分值权重条；锁定工期与规模并支持现场特殊条件快捷录入 |
| **T1.4** | Stage 3 升级：评分点覆盖雷达 + AI 拆子目 + 版式实时预览 + 强 CTA | `OutlineEditPage.tsx`、新增 `OutlineLayoutPreviewPane.tsx` | 左侧实时核对评分点覆盖；支持单章拆 3–10 子目；右侧预览中文/数字编号、单双线框与明暗标；右上角固定高亮「确认大纲，开始生成技术标」 |
| **T1.5** | Stage 4 & 5 升级：全局进度横幅 + 按目标页数删减 + 质检交付收口 | `TechnicalPlanHome.tsx`、`ContentEditPage.tsx`、新增 `PageBudgetTrimDialog.tsx`、`ReviewAndDeliveryStage.tsx` | 5 阶段步骤条流转顺滑；进度横幅实时展示阶段/节数/预计页数；支持按目标页数（如 100→42 页）发起精简；Stage 5 聚合高/中/低风险定位修复与导出 |

---

### 里程碑 M2（Phase 2B）：真 AI 模拟评标 + 多方案择优 + 图纸/清单解析增强
> **目标**：把会议纪要里最具差异化的“多方案生成 + 独立评标择优 + 看懂图纸清单”真正做实。

| 任务 ID | 任务名称 | 涉及模块 / 文件 | 交付与验证标准 |
| :--- | :--- | :--- | :--- |
| **T2.1** | 多方案版本与模拟评标数据库 Migration + sqlc 生成 | `00033_bid_variants_and_evaluation.sql`、`internal/store/` | `bid_plan_variants`、`bid_evaluations`、`bid_evaluation_items` 迁移可执行与回滚 |
| **T2.2** | 多方案版本快照、批量策略生成与一键择优激活服务 | 新增 `internal/service/variant/`、`internal/http/handler/variant.go`、路由注册 | 支持保存当前方案快照、按不同策略排队生成候选版、激活指定版本为主投标版 |
| **T2.3** | 独立 AI 模拟评标引擎（按评分办法逐条打分 + 评改联动） | 新增 `internal/service/evaluation/`、`internal/http/handler/evaluation.go` | 读取真实招标评分细则与标书正文，逐条输出分数/扣分理由/改进建议并校验总分一致；支持「按建议一键修订对应小节」 |
| **T2.4** | 前端接入真实评标与多方案择优工作台 | 重构 `AiEvaluationPage.tsx`、`shared/bridge/web.ts`、联动 `ReviewAndDeliveryStage.tsx` | 彻底替换静态示例数据，支持发起真模拟评标、查看历史记录、横向对比候选版总分与逐项明细、一键采纳修复与选定投标版 |
| **T2.5** | 施工图纸多模态解析 + Excel 工程量清单结构化摘要 | `internal/service/docparse/drawing_vision.go`、`spreadsheet.go`、`docparse.go` | 上传 `.png/.jpg/.webp` 施工图纸可提取尺寸/工况要点；大体积多 Sheet Excel 清单自动提炼技术摘要并注入大纲与正文 |

> **📍 验收门禁 G1（M1 + M2 完成后）**：使用肖总提供的真实招标文件、图纸、工程量清单走完 **立项投喂 → 评分解析与工况 → 评分大纲与版式预览 → 正文生成 → 一致性风控 → 多方案模拟评标择优 → 导出 DOCX/PDF** 全链路，输出实单样稿供肖总与评审专家检验。

---

### 里程碑 M3（Phase 2C）：施工进度计划 & 现场总平面布置图（可编辑并嵌入 Word）
> **目标**：补齐工程技术标核心施工图件，做到“AI 初拟 + 人工微调 + 高清出图（暗标黑白）+ 自动入 Word”。

| 任务 ID | 任务名称 | 涉及模块 / 文件 | 交付与验证标准 |
| :--- | :--- | :--- | :--- |
| **T3.1** | 施工图件表结构与 CRUD/渲染 API | `00034_engineering_charts.sql`、新增 `internal/service/charts/`、`internal/http/handler/charts.go` | 支持图件保存、AI 按工期初始化工序表、服务端 Chromium 高清渲染落入资产库 |
| **T3.2** | 施工进度计划编辑器（甘特图 + 双代号网络图 + CPM 关键线路） | 新增 `features/technical-plan/components/ScheduleChartEditor.tsx` | 可增删改工序与紧前关系，实时计算关键线路，支持甘特图/网络图切换与暗标黑白预览 |
| **T3.3** | 现场总平面布置图工作台（底图上传 + 施工图元拖拽标注） | 新增 `features/technical-plan/components/SiteLayoutEditor.tsx` | 支持上传底图并拖拽塔吊、临建、围挡、出入口、高压线警示与导改路线，自动生成图例与指北针 |
| **T3.4** | Word 导出管线自动嵌入已绑定章节的施工图件 | `internal/service/export/`、`internal/service/openxml/` | 导出 DOCX 与整本 PDF 预览时，已绑定的进度图与平面图按正确图注与尺寸自动插入对应章节（暗标保持黑白高清） |

---

### 里程碑 M4（Phase 2D）：商业化与轻资产运营后端闭环
> **目标**：把商业化前端入口接通真实数据库与服务，具备对外收费运营能力。

| 任务 ID | 任务名称 | 涉及模块 / 文件 | 交付与验证标准 |
| :--- | :--- | :--- | :--- |
| **T4.1** | 商业化配置、工单、邮件交付与额度表 Migration | `00035_commercial_and_orders.sql`、`internal/store/` | 4 张商业化表结构落地并带加密字段支持 |
| **T4.2** | 白银极速 / 黄金精编真实模型路由 | `internal/service/settings/`、`internal/service/agent/`、`SettingsPage.tsx` | 管理员可在设置页为白银/黄金档位分别指定文本模型配置，生成与评标任务按所选档位真实路由模型 |
| **T4.3** | 工程师协助工单落库与管理员处理面板 | 新增 `internal/service/commercial/`、`internal/http/handler/commercial.go`、`CommercialDialogs.tsx`、`SettingsPage.tsx` | 用户提交协助单真实入库；管理员后台可查看工单、指派工程师并更新交付状态 |
| **T4.4** | SMTP 成品邮件交付 + 会员额度扣减与付费解锁开关 | `internal/service/commercial/email.go`、`export.go`、`ReviewAndDeliveryStage.tsx` | 支持导出后一键发送成品至用户邮箱；支持按配置开启/关闭额度校验与付费解锁下载 |

> **📍 上线前门禁 G2（M3 + M4 完成后）**：由业务方安排“第二位不熟悉系统的试用人员”独立走通完整流程，汇总并修复全部可用性与数据问题，执行全量构建测试（`tsc --noEmit`、`vite build`、`go test ./...`、导出 DOCX/PDF 实测）全部通过后，正式进入对外推广阶段。

---

## 三、质量保障与风险控制

1. **每任务必跑回归**：
   - 前端：`tsc --noEmit` + `vite build --config vite.web.config.ts`；
   - 后端：`go test -p 2 ./...` + Goose 迁移升降级验证；
   - 导出验证：每次涉及正文或图件改动，必须实测生成 `.docx` 与整本 `.pdf` 确认无损坏、无乱码、图片比例正确。
2. **算力与成本防呆**：
   - 多方案批量生成默认推荐 `2–3` 份（上限 `10` 份），提交前弹窗明确提示预计耗时与消耗；
   - 图纸多模态解析仅对图片/扫描件触发，避免纯文本招标文件重复调用视觉模型。
3. **开发协作约定**：
   - 每次完成一个里程碑（M1 / M2 / M3 / M4），同步更新本目录 `README.md` 中的状态追踪表并输出实机演示验收记录。
