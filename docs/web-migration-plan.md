# 标书工作台 Web 版迁移计划

目标是沿用服务器上已有的 React + Go 工作台，让单用户通过浏览器完成当前桌面版的标书流程。首版使用一个工作区和一个当前投标项目，Go 服务继续使用 PostgreSQL 持久化现有结构化数据，源文件、Agent 会话和导出产物由服务器本地目录承载。浏览器负责交互，服务器负责解析、运行任务和导出。

```mermaid
flowchart LR
    B["浏览器里的 React 工作台"] <-->|HTTPS 上传、进度与下载| G["Go 工作台 API"]
    G <--> D["PostgreSQL 项目与任务状态"]
    G <--> F["服务器本地文件与会话"]
    G <--> A["Pi Agent 和配置的模型"]
    G <--> W["C# OpenXmlHelper 与文档渲染"]
```

## 当前进度

- 独立 HTTPS 入口运行 `0.1.67-web`。React 页面通过 Go API 使用服务器上的文档、任务和 C# OpenXmlHelper。[Web 工作台](https://llm.editor.vip:18451/)
- 公网浏览器实测登录、切换到「演示项目 · 园区巡检与维保服务」、打开「巡检作业计划」的 Word 预览并下载整本投标 DOCX。演示使用合成招标原件和正文。公网 API 另行复测 DOCX 导入、解析、商务手工回填、单章预览、模板样张及导出。
- 已发布多阶段目录、受限 HTML 正文、暂停续接、模板预览和默认模板、商务与技术章节混排、目录页码回填，以及全局事实、目录和单节正文的 AI 调整。无效正文导出时可以定位小节并发起修复。AI 工作流在隔离环境用模拟模型验收。
- Word 批量转 PDF 与逐页 JPG、正文查重与 XLSX 报告、废标项检查与 XLSX 报告、暗标程序检查及 Word 修复、资信图片附件均已发布并通过对应的本地浏览器验收。可研资料分析、目录和关键参数路由已发布；本地浏览器验证了各步骤输出及刷新恢复。
- 多份 Word 抽章、选段块过滤、已有商务规则表填写和加行、目录及规则页码回填已发布，使用实际 OpenXmlHelper 夹具验证。暗标 AI 预设提取、文本复核及修复和 PNG/JPEG 转灰度已发布。浏览器确认复核结果在刷新后仍可见，修复副本可下载。
- 文档知识库验证了浏览器文件选择、Word 解析、文档移动、中文搜索、查看、删除和刷新后的状态恢复。技术正文知识引用和知识条目提炼均已使用真实模型及合成资料验收，提炼条目可追溯到源块并通过搜索回读。
- `0.1.7-web` 已发布 Word 内嵌图片暗标复核、扫描件 OCR、商务规则表重建和插表及商务复选组。OCR 样本同时验证了原正文、中英文图中文字、两级书签和两页 JPG。先前生成的商务模版重新提取后可使用新识别的表格位置和复选项。公网再次验证 Word 导入、商务字段确认、单章预览和整本下载。
- `0.1.8-web` 发布可研正文生成、暂停续写、章节编辑和 Word 导出，浏览器下载确认保存后的章内容及附表。查重补齐目录和图片结果，使用真实 DOCX/PDF 验证，Excel 包括元数据、目录重复、文件相似度和重复图片。资信附件可从商务复核页确认并写入 Word。
- 招标解析的待答问题可以在刷新后重新加载，答复后恢复 Agent，并保留解析结果。智能体状态使用服务器健康检查和当前项目任务。插件管理可安装、启停、配置和卸载 Web 桌宠。
- `0.1.9-web` 发布商务择一字段、金额大小写联动和重复段落条目。旧商务模版重新提取后可生成这些字段。查重覆盖 DOCX/PDF 深层元数据和旧版 OLE 文件流目录。Word/PDF/Excel 回归使用合成文档。文本、生图、MinerU 密钥的掩码、保留和清空，以及登录会话撤销已通过隔离环境验证。
- `0.1.10-web` 发布可研自然化审校和商务清单空行清理。用三章合成可研浏览器实测审校阶段暂停和续跑，保留人工修改和金额等依据。商务 Word 验证只保留已填写的清单行和预印条件，清空后保留首个可填行。
- `0.1.11-web` 发布按目录位置生成商务正文和附表，Word 验证了文字与资信附件、章节位置及页码引用。原方案作为全局事实和正文生成的材料，恢复时校验原方案版本。Agent 自动回答设置可保存，同一问题支持倒计时、取消倒计时和手工提交。
- `0.1.12-web` 发布纯商务正文直接进入字段复核、混合标书等技术正文和商务复核都完成后再结束、逐章套用导出模板，以及生图、文本、JeV 等设置页独立保存。商务生成用隔离模拟模型核对暂停续跑、两种完成顺序和 Word 中的字段位置。
- `0.1.12-web` 的发布脚本曾遗漏 Agent 的容器监听地址与任务目录，导致 Go 无法访问 Agent。已经修复运行配置。检查了 Agent 与浏览器渲染进程的容器间连接、共享 Agent 目录和鉴权后的 HTTPS Agent 状态。
- `0.1.13-web` 发布原方案保留内嵌原图、全纲分配和单节增量生成，恢复任务按原任务 ID 继续。两章原文、两张图及表格用真实 DOCX、模拟模型和隔离数据库回归。可研页面实测导入旧版多表 Excel。设置页新增通过真实 Pi 侧车的分步自检。模拟模型验收包含普通响应、SSE、工具、产物、失败报告、多模态原始图片和 JSON 修复。公网浏览器实测项目切换与刷新、Word 预览、下载、版本显示和退出登录。
- `0.1.14-web` 发布原方案目录保留、AI 单节调整原图校验、Agent 执行监视器，以及资产库、上传占用和过期临时上传清理。隔离环境覆盖六级目录、同名小节、漏图退回修复及失败保留旧正文。执行监视器实测项目切换、任务运行及结束、开发者模式关闭后清空数据。清理测试确认保留其他用户和刚读过的上传。
- 合并监视器补丁时遗漏了存储路由注册。已重新部署补回路由和浏览器参数映射。公网浏览器实测打开存储面板、切换项目、刷新后进度与正文页均为 `2/2`、导出 Word 和退出登录。
- `0.1.15-web` 发布 MinerU 轻量和精准解析，默认继续使用本地解析。隔离验收覆盖招标文件、可研资料和知识库的上传、轮询、读回、格式回退及失败恢复。商务 Word 的分标段位置与本地原件无法对齐时，界面提示使用本地解析重新导入。首次夹具配置错误，一份 84 字节的合成文件发给了公开 MinerU-Agent，未涉及用户文件或真实 Token，后续应用验收在无公网的容器网络中复跑。
- `0.1.15-web` 保护当前可续写任务的工作区，并约束任务历史查询范围。隔离 PostgreSQL 的实际定时清理已验证当前暂停、出错和运行中任务均能保留，已被替换的任务按规则清理。公网复测了项目选择、进度、Word 预览和下载、存储面板与退出。
- `0.1.16-web` 发布商务字段自动确认与开发者扩写替换。实际 PostgreSQL 和 OpenXmlHelper 验证了暂停撤销、恢复重排、人工编辑抑制、后台确认保留已有值、并发手工提交只生效一次。旧版已经在等待的商务确认保留手工操作。扩写测试与桌面共享替换规则，已验证唯一命中成功、重复位置拒绝和原文保持。
- `0.1.17-web` 发布多文本服务商档案、Go 直连高级参数、正文兼容生图、Token 统计和版面预算的 Word 样张。隔离环境验证生图设置用真实生成结果判定状态，Word 中嵌入图片字节与生成结果一致。Token 统计读取直接请求和 Pi 回合返回的用量，当前按服务进程累计，可在网页重置。Word 样张先用模板占位图。
- `0.1.18-web` 发布一级目录候选确认，以及 Pi 的输出上限、可选温度和推理档位。隔离浏览器验证自动确认、手工选章、刷新保留截止时间、稍后处理与重新打开。按原方案提取目录仍直接落库。Pi 使用模拟服务验证高级参数与两轮工具调用。
- `0.1.19-web` 发布 Pi 普通响应、开发者版面真实配图与只读插件市场。隔离测试用真实 Pi SDK 核对两种请求模式的工具调用、缓存 Token、错误和取消。普通模式等待上游完整 JSON，支持标准函数工具调用。Chromium 与 C# 助手验证了三种配图均写入 Word，其中 AI 图片使用模拟服务。市场在 Chrome 验证了加载、失败保留、空目录和外链，官方目录验收时返回空列表。[三种配图 Word](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/版面预算三种配图-0.1.19.docx)
- `0.1.20-web` 发布一级目录等待确认的重启恢复。仅重启 Go，以及先停 Go、重启 Pi 后启动 Go，均以原任务 ID 恢复候选和 Pi 历史。缺少会话文件或可恢复模型配置时，页面提示重新生成。运行中的 Pi 单独故障并产生失败终态时走同一重新生成入口。公网 Chrome 复测项目、正文预览、Word 下载、存储面板和「关于 → 下载此版本源码」。下载包 SHA-256 与构建归档一致。[演示截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/workbench-web-0200.png)
- `0.1.21-web` 发布官方邮箱验证、会话、余额、退出和官方文本模型，加入生图服务商独立档案、专用协议及 ComfyUI。官方账号使用隔离假服务验证 Go、Pi 工具、会话清理和精确余额；生图覆盖兼容服务、官方 SSE、火山、Agnes、Gemini 和 ComfyUI 手工、历史及自动工作流。文本上游返回 HTML 错误时，Chrome 可查看脱敏原文，样本验证无外部资源请求。
- `0.1.22-web` 发布官方账单、充值订单、关闭订单、开票、带版本重提和加密抬头草稿。隔离测试确认读取不产生订单写入，主动操作按次生效。充值二维码在浏览器当前会话内有效。存储面板增加样张配图和已释放的 Agent 工作区，实测并发清理保留当前任务、业务资产和其他账号的文件。此版本起，新上传但尚未导入的文件在服务重启后可继续导入，过期后纳入清理。
- `0.1.23-web` 发布可研一级目录 AI 调整、官方市场目录及官方文本模型余额不足事件。可研目录已验证成功回写和并发编辑保护。公网 Chrome 打开易标桌宠详情卡，复测了 Word、存储分项、源码下载和退出。API 与 Agent 日志已启用 20 MB 文件轮转，每个容器保留最多 4 个文件。[线上工作台截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/workbench-web-0230.png)
- `0.1.24-web` 发布官方兑换码和官方邮箱账户共用的生图接入。隔离 PostgreSQL、Go 与 Pi 验证了兑换精度、刷新余额、HTTP 402 事件、官方图片测试、生成和退出后状态。验证使用假服务。公网 Chrome 复测了演示项目、正文与 Word、官方插件市场、存储面板、源码和退出。[线上工作台截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/workbench-web-0240.png)
- `0.1.25-web` 发布整本 AI 调整及导出失败后的修复和重试，以及正文格式自检。隔离测试使用真实 PostgreSQL、Pi、C# 助手和 Chromium，模型由模拟服务提供。验证范围包括一次改多章、重排和新增章节、保留未改正文与原图、导出预检及实际 Word 转换错误后按原配置重试。格式自检覆盖跨页图片引起的留白、补写、复测、暂停和续接。[线上工作台截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/workbench-web-0250.png) · [隔离整本调整截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/document-adjustment-0250.png)
- Chrome 公网复测通过演示项目刷新回读、单节 Word 预览、整本 Word 下载、官方市场目录、存储面板、源码下载、版本显示及退出。一次官方市场图标请求被远端断开，市场目录和详情可打开。[演示 Word](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/园区巡检与维保服务-0.1.25演示输出.docx)
- `0.1.25-web` 发布包与回滚文件位于服务器 `/opt/openbidkit-web-migration/releases/0.1.25-web`。源码归档 SHA-256 为 `e5b801904d822f2d0ec83c3940c947a531727807d972f3303ca5ed96850a6554`，与 Chrome 下载一致。独立 PostgreSQL 迁移至 29，Go 与 Agent、渲染服务的健康检查通过。之前的隔离恢复演练覆盖数据库、演示项目、Agent 目录及 74 个业务文件校验值。原 Web 服务仍监听 `5180/8090`。[部署说明](../web/yibiao-web/deploy/README.web.md)
- `0.1.26-web` 发布正文生成时自动编制规则表、整本调整的持续会话和商务字段编辑，以及 AI 修改目录后重编规则引用。隔离验收通过纯商务与混排，暂停续跑、失败重试、重置后清除旧填值、规则重编失败保留旧目录和商务 Word。整本 Word 及章节预览对齐选用模板、未生成章节、商务封面及目录页。测试使用模拟模型和真实 PostgreSQL、OpenXmlHelper、Chromium。[整本 Word 验收样本](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/Web整本Word导出验收样本.docx)
- 公网 Chrome 复测 `0.1.26-web` 的演示项目、正文预览、Word 下载、市场、退出和源码。发布前备份了独立数据库、LocalFS 及 Agent 工作区。已下载源码 SHA-256 为 `64bbcd464341b90c7b45f0dee376c4a1b834940d87d3e93610fa68027f4504b1`，和服务器归档一致。原服务端口 `5180/8090` 仍监听。[公网截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/workbench-web-0260.png) · [公网演示 Word](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/园区巡检与维保服务-0.1.26演示输出.docx)
- 技术标、纯商务标和整本投标的合成样本通过隔离 Chrome 项目切换、章节 Word 预览和浏览器下载。使用预制演示正文。独立环境的三类 DOCX 上传及解析也已验证。[样本、浏览器结果和验收脚本](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/README.md)

- `0.1.27-web` 发布整本调整中的 HTML、Mermaid 和模型配图，以及商务 Word 底稿普通段落增删改。隔离环境用模拟模型和真实 Chromium、OpenXmlHelper 验证三类配图与原图同时写入 Word。底稿测试确认表单和规则表保留，拒绝跨段书签及 Word 域范围内的编辑，并按原设置重放导出。[配图验收记录](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.27整本调整配图验收.md)
- `0.1.27-web` 发布 Agent 执行时间线、商务章节自动预览与按投标类型命名下载文件。Chrome 验证时间线的刷新恢复、断线补回及项目切换。时间线保存在当前 Go 进程，服务重启后清空。[Agent 时间线截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/agent-monitor-timeline.png)
- `0.1.27-web` 在试用站新增三个合成演示项目。Chrome 公网逐个验证了项目切换、技术章或商务章自动预览、整本导出和文件名，下载的三个 DOCX 已检查 ZIP 完整性。导入前通过 API 核对目标名称，导入后验证 11 个既有项目的列表内容。[整本演示截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/公网/full.png) · [整本演示 DOCX](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/公网/full.docx)
- 服务器 `/opt/openbidkit-web-migration/releases/0.1.27-web` 留存发布包、切换前 PostgreSQL 与 LocalFS 备份，以及回滚文件。Chrome 下载源码 SHA-256 为 `a69cd7c38e9658fd1bc1e0bd33fb1de6ab2034c28a859bda665d05145c66c4c7`，与服务器归档一致。

- `0.1.28-web` 发布普通商务表格静态单元格改字，以及 Agent 单个任务的执行、入库状态、时间线和已登记产物详情。真实 Word 夹具只改目标文字，表格结构、相邻表单值、合并格及书签均保留。Chrome 验证了任务详情实时更新、刷新恢复和窄屏关闭。Go 与 PostgreSQL 样本核验项目和任务的对应关系。[商务表格验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.28商务表格验收.log) · [Agent 任务详情](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/agent-monitor-task-detail.png)
- `0.1.28-web` 已在公网 Chrome 复测三种演示的章节预览、Word 下载与版本、源码。数据库、业务文件、Agent 目录和先前入口已备份至服务器发布目录。源码 SHA-256 为 `e1f798d9cbb904eea1e34936a7ac29ba99ce82e38b508fbbe84fc711540bbf26`，与 Chrome 下载一致。[整本演示截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.28公网/full.png) · [整本演示 DOCX](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.28公网/full.docx)

- `0.1.29-web` 发布投标工作台断线后自动读取后台状态、普通商务表格数据行增删、导出失败阶段与组装正文记录及 Web 更新日志。隔离 Chrome 验证了后台离线完成后恢复同一任务，三种投标模式在暂停后刷新仍可用原任务 ID 续接，以及切换标段后读取对应招标材料。真实 OpenXmlHelper 验证了普通行增删、保护原表单和书签及按原排版重放。[断线验收记录](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/断线与续接/fixed-offline.log) · [商务表格 Word 样本](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/普通商务表格增删行.docx)
- 公网 Chrome 再次通过技术标、商务标、整本投标的章节预览及 Word 下载，验证了版本、更新日志、隐私声明、退出和源码下载。服务器 `/opt/openbidkit-web-migration/releases/0.1.29-web` 留存切换前数据库、LocalFS 和 Agent 备份及回滚文件。浏览器下载的源码 SHA-256 为 `41b010f0b32f7df17b388ab0227fb504e4c5f0bdfa1c10e17da5751ede692520`，与发布归档一致。[整本投标截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.29公网/full.png) · [整本投标 DOCX](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.29公网/full.docx)
- 从 `0.1.29-web` 切换前备份在独立、无公网网络的 PostgreSQL 容器完成恢复。恢复了 14 个在用项目，其中 3 个是新合成演示。已登记的 141 个独立 LocalFS 文件全部通过大小及 SHA-256 校验，Agent 工作区目录同时解包。
- `0.1.30-web` 发布当前项目的顶部任务状态、整本 AI 调整历史、复杂表格周边的控件定位保护、按项目约束导出、规则表报价留空、整本 Word 自动修复、可研专用分页和更贴合原件的一级目录提示词。公网 Chrome 验证项目、章节 Word 预览、下载、版本、源码及退出。下载源码 SHA-256 为 `d5e1e0f529b1072904fb611363a29340e14485200d7af8c27b83940480850831`。切换前的数据库、业务文件和 Agent 备份在服务器发布目录，原服务两个端口已确认仍在监听。[公网截图](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.30公网/workbench-web-0300.png) · [可研 Word 样本](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研报告-Web导出验收.docx)
- 使用 MiloRouter `deepseek-v4.1-flash` 在独立部署完成三种投标流程。技术标生成事实和正文。初版商务标与整本投标需要手工纠正目录，随后用真实模型完成规则表和商务字段确认。三份文件都从 Chrome 下载并检查 Word 结构。新版一级目录提示词另用纯商务和混合标复测，两次都自动识别规则表，确认生成并导出，未改写候选目录。所有材料均为合成样本。[三类 Word、截图和验收日志](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/真实模型)
- `0.1.31-web` 发布纯 Word 招标材料的目录来源定位。商务标和整本投标先核对原件标题、来源及块范围，确认后随目录节点保存。两份同名 DOCX 的隔离端到端验收通过。改名、重排及任务重放保留节点 ID 与原件位置，模板提取保留所选原件的范围。公网 Chrome 验证章节预览、Word 下载、版本、源码和退出，下载源码 SHA-256 为 `fddece410167623da2ec44876c9edeb10c048aab5aabd4cc79d73de59e2a5c1c`。[端到端验收日志](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/Word原件定位/smoke.log)
- `0.1.32-web` 增加 Word 与 PDF 混合来源定位和官方匿名开户、邮箱绑定。实际 PDF 由 Poppler 解析，隔离验收确认中途重启后继续原任务，以及 Word 模版仅抽取 Word 中确认的范围。官方账户通过本地模拟服务验证开户、退出恢复、邮箱绑定与余额刷新，真实官方开户和发信待验。公网 Chrome 验证 Word、更新日志、源码和退出。下载源码 SHA-256 为 `ef24cf60671a347f199ffaabf11271c95e7ebc5c90101efce2e2c80bc06125df`。[Word 和 PDF 重启验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/Word与PDF定位/mixed-restart.log) · [模拟账户验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/official-anonymous-account.png)
- `0.1.33-web` 发布规则表评分依据筛选、暗标上传文件使用文档解析器、Mermaid 与 HTML 独立渲染并发设置。Go 全量测试、前端类型检查及隔离 Chromium/真实 OpenXmlHelper 回归通过。公网 Chrome 再次通过章节预览、Word 下载、更新日志、源码和退出，下载源码 SHA-256 为 `57e445827f13ebcffef8e2ecefa5840dae989a9ee97eeafb2a1eb8466278c1ec`。服务器保留切换前备份和回滚入口。[公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.33公网/workbench-web-0330.png)
- 从 `0.1.32-web` 切换前快照恢复 14 个项目，并校验数据库引用的 147 份文件大小和 SHA-256。Agent 工作区也完成解包。恢复使用服务器上独立的无网容器。[恢复日志](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.32公网/restore.log)
- `0.1.34-web` 发布整本 AI 调整对话和商务 Word 表格兼容修复。隔离 Chrome 用模拟模型及真实 Pi、PostgreSQL 验证同一窗口连续提交两轮、上下文沿用、刷新恢复和项目隔离。API 验证重启后重试及重置清除记录。真实 OpenXmlHelper 验证横向合并行和承载嵌套表格的行保留，普通空行继续清理。缺少表格属性的旧底稿修复后通过 Open XML SDK 校验。[整本 AI 调整证据](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.34整本AI调整)
- `0.1.34-web` 在公网 Chrome 复测技术标、商务标、整本投标三种演示的章节预览和 DOCX 下载，以及市场、存储、更新日志、源码和退出。浏览器下载归档 SHA-256 为 `4bdeb3c4860323f6187c6fe6aee0298c6818a709df2c57e93b8d2d4d255689e0`，与重新打包后的源码一致。独立试用的数据库、业务文件和 Agent 工作区已备份，原有服务端口 `5180/8090` 仍在监听。[公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.34公网)
- 确认真实 MinerU-Agent 轻量解析可处理合成 DOCX。LibreOffice 核对整本演示、商务规则表和可研 Word 的分页及目录链接。真实 MinerU 精准解析保留为待验，Microsoft Word 桌面版的兼容性检查为补充证据。[Word 与 MinerU 验收记录](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/Word分页与MinerU验收/验收记录.md)
- `0.1.35-web` 修复全新工作区并发创建多个默认项目，16 个并发请求共用同一项目。Chrome 核对创建、改名、刷新、取消删除、确认删除和保留最后一个项目。模板从服务器读取实际安装的字体，浏览器验证保存、重新打开及下载 Word 中的字体。整本 Word 转换失败后向修复会话提供转换动作、选项和结果摘要，用真实 OpenXmlHelper 触发重复目录错误后已验证修复通过。重试再次失败产生的诊断更新待补。[项目管理](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/项目管理) · [服务器字体](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/服务器字体验收) · [Word 转换诊断](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/Word转换诊断)
- `0.1.35-web` 首次启动因归档权限自动回滚到 `0.1.34-web`。部署脚本修正了 Agent 脚本和源码归档权限。重新发布后 Chrome 通过登录、章节 Word 预览、整本下载、市场、存储、更新日志、源码和退出，源码下载 SHA-256 为 `ff58a9a482fb78fea7ba142a70c7d02aca308a2933432936ed386b9f8f2ca845`。原有服务端口 `5180/8090` 仍监听。[公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.35公网)
- `0.1.35-web` 公网 Chrome 再次通过技术标、商务标和整本投标三个演示的章节预览及 DOCX 下载。从本次切换前备份在无网容器恢复 14 个活动项目、检查 192 条文件记录并解包 Agent 工作区。[演示及恢复日志](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.35公网)
- `0.1.36-web` 发布 Word 装饰页眉页脚和整本独立首页。真实 Chromium 和 OpenXmlHelper 验证模板样张、整本及仅技术内容套用模板。LibreOffice 核对整本和仅技术模式的实际页码及目录链接。连续两次真实转换失败后，Pi 读取最新诊断，第三次按原模板成功导出。公网 Chrome 通过登录、预览、下载、源码和退出。[模板及首页验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/模板范围与首页验收/验收记录.md) · [转换重试](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/Word转换诊断/retry-integration.log) · [公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.36公网)
- `0.1.37-web` 发布投标和可研的整本排版预览。LibreOffice 读取本次导出的 DOCX 文件，浏览器直接查看 PDF。公网 Chrome 确认合成投标的三页预览、中文正文、表格和六个目录目标，实际点击「技术部分」跳到第 3 页。隔离测试验证另一项目无法请求该预览，且源 DOCX 字节一致。公网 Chrome 复测了源码与退出，源码 SHA-256 为 `3efd9314785bace259f8b9beb551abcc8d2ee3fd2f6f4bedcbc0c2c09b130367`。[公网预览及样本](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.37公网)
- `0.1.37-web` 的技术标、商务标和整本投标三种演示均通过公网 Chrome 单章预览、DOCX 下载和整本 PDF 预览。隔离 Chrome 可研样本启用封面、编制说明和附表时预览四页，关闭时只显示一页正文。两组均从真实导出完成窗口打开分页预览。[三类投标](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.37公网/三类演示) · [可研验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研排版验收)
- `0.1.37-web` 隔离 Linux 验证两份文件名和原章节标题均相同的 Word 能按各自来源定位、回填并合并。整本保留两种嵌套锁定控件，拒绝越界编辑。生成的 PDF 为四页，页脚从第 7 到第 10 页，三条目录链接与显示页码一致。该样本的内容和编辑操作为合成数据。[复杂商务底稿验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/复杂商务底稿/验收说明.md)
- `0.1.38-web` 在正文状态和整本 AI 调整记录中增加修复后排版预览。隔离 Chrome 使用真实 Pi、OpenXmlHelper、PostgreSQL 和模拟模型，验证连续两次转换失败后生成修复稿、两个入口与刷新后预览均读取同一 Word 资产、预览内下载成功。公网通过登录、章节预览、整本 PDF、源码校验和退出。原服务端口仍在监听。[修复产物验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/修复产物排版) · [公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.38公网)
- `0.1.39-web` 商务模版按当前标段、招标材料和资信库预填字段，复核后回填 Word。纯商务标通过同一任务暂停、续跑、模型失败重试和人工复核。混合标经登录后的 Chrome 完成预填、改值和导出。真实 OpenXmlHelper 与 PostgreSQL 验证两处同名自动字段共用同一取值、人工同名项保留、两行人员分别填写及资信附件原字节保留。模型为本地模拟服务，混合标技术正文为预置内容。[商务预填验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/商务模版AI预填)
- `0.1.39-web` 修复共用 Word 表格的多标段底稿提取。隔离 Linux 通过两份同名原件甲 → 乙 → 甲切换再提取，保留当前标段行、公共表头及单行内容控件，排除另一标段的数据，复核了纵向合并。既有底稿重新提取后应用新行为，嵌套表格和一个控件包裹多行仍按整块筛选。公网 Chrome 通过登录、章节预览、整本 PDF、源码校验和退出，原有服务端口仍监听。[跨标段验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/复杂商务底稿/跨标段/复现说明.md) · [公网验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.39公网)

- `0.1.40-web` 发布整本排版 PDF 下载。公网 Chrome 验证演示项目、单章预览、DOCX 下载、PDF 预览与下载、版本、源码和退出。整本 PDF 为三页，在浏览器内点击「技术部分」跳至第 3 页，下载内容与预览字节一致。下载源码 SHA-256 为 `5c0b23968250e44aff318707990b238dfe8a544c62447dd97ad1b8c9c0e7663c`。切换前已备份数据库、资产和 Agent 工作区，原服务端口 `5180/8090` 仍在监听。[公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.40公网>)
- `0.1.40-web` 补齐知识库后台解析与原件重试、共用 Word 表格的多行锁定控件及自定义 XML，以及批量双层 PDF。知识库使用模拟模型在 Chrome 验证上传后自动提炼、无模型时等待及条目查看，隔离 PostgreSQL 核对解析中断、原件重试和并发去重。OpenXmlHelper 验证多行控件及自定义 XML 的双向筛选、纵向合并与清除空控件，嵌套表格按整块定位。批量转换在隔离 Chrome 验证了上传、同时导出两页 PDF 与 JPG、重新载入任务；PDF 每页图像与独立 JPG 字节相同，保留正文、OCR 扫描文字和五个书签。[知识库](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识库自动提炼验收>) · [Word 多行控件](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/复杂商务底稿/多行控件/fixed.log>) · [批量转换](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/批量转换验收/0.1.40双层PDF>)
- `0.1.39-web` 用真实 MiloRouter 和合成材料复测商务字段预填，确认两行人员分别匹配、人工项保留、确认后回填、资信图片与原始字节一致。该次验收使用预设目录及原件定位。[真实模型预填](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/商务模版AI预填/真实模型>)
- `0.1.40-web` 用真实 MiloRouter 在同一隔离项目识别两个标段，依次选择并完成招标解析、两份同名 Word 的目录定位、商务字段预填及导出。两个样本都保留当前标段的两份原文和联动字段，均无另一标段内容。验收从两份合成原件开始，过程中确认模型结果。[跨标段真实模型验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/真实模型/跨标段>)
- 可研的 `0.1.40-web` 前端使用隔离的 `0.1.37-web` 后端验收新下载入口。Chrome 完成整本 Word 导出、预览及下载，含封面、说明、正文和附表的四页 A4 PDF 与浏览器预览字节一致。[可研 PDF 下载验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研排版验收/0.1.40 PDF下载>)
- 从 `0.1.40-web` 切换前的备份，在无网 PostgreSQL 容器恢复了 39 个项目和 205 条资产记录，并在独立目录展开 211 个资产文件和 Agent 工作区。[恢复演练](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.40公网/恢复演练.log>)
- `0.1.41-web` 修复只沿用原方案目录时技术正文被识别为商务模版的问题，以及补编商务附表的字段声明与分页引用。隔离真实模型确认同名替换原方案后仅生成指定章节，新来源图片在 Word 中逐字节一致。合成商务标在两轮测试中补编所需的独立附表，人工编辑后写入 Word 和 PDF。Linux 核对承诺书起始编号为 7 时，附表引用显示 `7 至 7`。已导出的旧文档需要重新导出才能应用书签与页码修正。[原方案替换](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/真实模型/原方案替换复用>) · [附表与页码](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.40应答附表隔离修复/验收记录.md>)
- `0.1.41-web` 公网 Chrome 核对项目、章节预览、Word 下载、整本三页 PDF、目录跳转、同字节下载、版本和退出。下载源码 SHA-256 为 `f72e8e7adf2565bf99b8468e47f708bc285a071c9545084ca235c33e4a4a9080`，原服务端口 `5180/8090` 保持监听。隔离 PostgreSQL、C# 助手与 Linux LibreOffice 验证页码显示、目录跳转及源 DOCX 字节不变。[公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.41公网>)
- `0.1.42-web` 发布废标检查三轮复核、长投标包分段取证和错别字原文核对。隔离 Chrome 导入两份合成投标文件，观察三轮进度，刷新复查分文件结果并下载四张工作表的 Excel。长文定向测试验证不同文件中的工期证据能汇总到同一次复核，以及虚构引文被排除。浏览器验收使用模拟模型；当证据超过一个请求容量时按主题分组，只凭当前组未提及某材料时不判缺失。[废标项浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/标书检查验收/0.1.42废标项复核>)
- `0.1.42-web` 支持在一次整本 AI 调整中编辑同一表格的多个静态单元格，包括常见横向合并和纵向合并的起始格。真实 C# 助手验证了保留合并范围、书签、粗体及锁定字段，字段可再次回填。转换任务缺失结果或输出、超时和失败时，整本修复记录包含任务 ID、阶段和当前可用的结果信息。原始转换目录是临时数据。
- `0.1.42-web` 公网 Chrome 核对项目、章节、整本 Word、PDF 目录跳转与同字节下载、版本、源码和退出。下载源码 SHA-256 为 `ee0108bd5fbef4c41144b102454837fc591759ba2955bebb8dd186751fe5a35f`。已备份独立部署数据，原服务端口 `5180/8090` 仍在监听。[公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.42公网>)
- 补充归档 `0.1.41-web` 的整本投标 Chrome 联验。使用模拟模型及预置目录，在原任务中暂停、刷新、续写、断线重连，确认商务字段并下载 Word。两张原图字节和顺序一致，原表格内的图片在生成章节中作为独立图片出现。Linux 生成三页 A4 PDF，Chrome 点击目录跳转到第 3 页，预览与下载的文件字节一致。[整本投标浏览器联验](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.41整本浏览器联验/验收记录.md>)
- 隔离 Chrome 用 `0.1.43-web` 核对废标检查三轮的数字进度、两份投标文件的错别字原文行号、按文件筛选、刷新恢复和四张工作表的 Excel 下载。使用合成投标材料和模拟模型。[废标项检查验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/标书检查验收/0.1.43废标项复核>)
- `0.1.43-web` 支持按多层表路径替换商务底稿中的静态单元格文本。真实 C# 助手区分外表、同名兄弟表和更深内表，并核对字段锁、书签和错误位置保护。进程池用可控超时测试确认残缺输出不会被取回，下一次请求可启动替代进程。完整 Go 竞争检测通过，Linux 发布构建通过。
- `0.1.43-web` 公网 Chrome 验证项目、章节预览、整本 Word 下载、三页 A4 排版以及目录跳到第 3 页。预览和下载的 PDF 字节相同。把同一 PDF 以本地 blob 预览重开，用 Chrome 打印并另存为 PDF，核对三页中文文本、A4 纸型及逐页渲染像素一致。已备份独立部署数据，原服务端口 `5180/8090` 仍监听。浏览器下载源码 SHA-256 为 `8f98f8a9bdb4292a3fe0a8e2c185192f42617771e92e26234c9577b2e67cdf0b`。[公网验收与打印样本](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.43公网>)
- 同一份带原生锁定控件和横向合并分段的商务 Word 规则表通过桌面基线和 `0.1.43-web` 回填。两端都能按样板增行并保留合并和外层控件。应用已有字段控件包裹的内表在两端规则编制范围之外。桌面预览只读，桌面整本 AI 调整可以用本地脚本修改底稿。Web 已提供常见表格编辑操作，任意底稿行列结构调整仍有差异。[商务底稿结构范围](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/复杂商务底稿/0.1.43表格结构范围/范围核对.md>)
- `0.1.44-web` 补齐可研正文的知识库全文引用和自动匹配。隔离 Chrome 验证勾选所需文档、生成目录和参数、正文审校、按章节匹配并在刷新后恢复。使用合成资料及回环模型。[可研知识引用验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研全流程验收/知识库正文引用/验收记录.md>)
- `0.1.44-web` 原方案导入保留多层嵌套表格的文字和原图位置，并支持重新导入 Web 导出的含图 Word。合成样本比较桌面解析、修复前后 Web 结果、图片校验值及原 Word 块位置，普通表格继续沿用既有 Markdown 格式。[原方案导入复测](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/原方案嵌套表导入/验收记录.md>)
- 隔离环境用真实 Pi、模拟模型和 C# 助手验证嵌套原方案的导入、范围还原、正文保存、Word 导出和分页 PDF。三张原图在 Word 中保留内外表位置和字节，PDF 两页 A4 的文字及原图像素一致。样本预置正文目标，模型按原位输出表格。[嵌套原方案端到端](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/嵌套原方案导入导出/验收记录.md>)
- `0.1.44-web` 公网 Chrome 通过整本 Word、目录跳转、PDF 下载、更新日志、源码下载和退出。使用同一 PDF 复测本地 Chrome 打印，三页 A4 文字和渲染像素一致。下载源码 SHA-256 为 `bd01f37b460b97fd0dcd5852f9e1683aab75e6a1d2dfa24ae11eb54a0d46175a`。独立入口发布前备份完成，原服务两个端口仍监听。[公网回归与打印样本](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.44公网>)
- `0.1.45-web` 导出整本时清除商务模版中的未填签章占位。合成样本从导入到 Word、PDF，通过真实助手核对签章留白、原样式和已录入签章、普通字段占位以及待填项数量，商务章节预览前后一致。[签章留白验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/商务签章导出/验收记录.md>)
- `0.1.45-web` 汇总整本 Word 预检的无效正文。错误提示显示问题章节数和前几条原因，修复任务读取完整有序清单。隔离 API 和 PostgreSQL 验证整本和仅技术内容两种模板范围。Chrome 验证手动和 AI 修复两种入口，实际修复工作区保存两处问题及原小节定位，模拟侧车在模型启动前结束。[多小节预检验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/Word转换诊断/多小节预检/验收记录.md>)
- `0.1.45-web` 公网 Chrome 验证版本、Word、目录第 1 页跳至第 3 页、PDF 下载、源码和退出。用同一 PDF 复测 Chrome 打印，三页 A4 的中文文本和渲染像素一致。源码 SHA-256 为 `5880d0976caf0085298a4e2ce1eedacc1168e6dfe4decdee726c6ccb21e7187f`。发布前已备份独立部署，原端口 `5180/8090` 保持监听。[公网验收与打印样本](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.45公网>)
- `0.1.45-web` 隔离 Chrome 联验纯商务标上传、金额大写联动、勾选与择一、清单填值、资信附件替换以及规则页编制失败后的重试。刷新后核对字段，下载 Word 与 PDF，确认预印行、选定图片字节和页码。测试预置目录与合成资信图片，规则编制使用模拟模型。[纯商务浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.45纯商务浏览器/验收记录.md>)
- `0.1.46-web` 可研正文在 Go API 重启后以原任务 ID 暂停并可继续。隔离 Chrome 在第一章审校结束后中断服务，恢复时显示 79% 的进度，只审校剩余两章。使用合成项目和本地模拟模型。[重启续写验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研全流程验收/服务重启续跑/验收记录.md>)
- `0.1.46-web` 商务清单章节预览保留全部可填行。整本 Word 在另存的副本中移除未用行，整表未填时保留首条。隔离 API 和真实助手验证了仅填中间行、重开复核继续使用末行、合并行与段落式重复条目，以及从旧存档恢复预览。[商务清单验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/商务清单复核与导出/验收记录.md>)
- `0.1.46-web` 技术正文按项目选择建立知识库全文及索引快照，继续原任务时校验原文件并恢复各章提示。独立 PostgreSQL 校验空选择、同名条目、指定资料、失败文档及项目范围。真实 Pi 和模拟模型验证切换项目资料后按原任务 ID 续写，仍读取原快照的全文。改动文件时返回提示，任务保留暂停。[技术标知识引用验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.46技术标知识引用/验收记录.md>)
- `0.1.46-web` 公网 Chrome 核对章节预览、Word 下载、目录从第 1 页跳到第 3 页、同源 PDF、版本、源码和退出。用下载的同一 PDF 复测 Chrome 打印，三页 A4 中文文本和渲染像素一致。源码 SHA-256 为 `70464b34c606d6cdda0ba227437dec540d88b33847020c1bbb77d8548a7eebf0`。原入口两个端口保持监听。[公网验收与打印样本](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.46公网>)
- 在无公网的临时 PostgreSQL 及独立目录恢复 `0.1.46-web` 发布前备份。恢复 39 个项目、219 个资产文件，213 条有效资产记录与文件大小和哈希匹配。Agent 目录归档可展开，该备份当时无 Agent 文件。[独立恢复日志](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.46公网/restore.log>)
- `0.1.47-web` 的 Word 导出预检逐条列出异常小节。隔离 Chrome 在两种错误返回路径上核对问题顺序、逐节修正入口和整本修复入口。发布构建的 Linux OpenXmlHelper 验证了两层嵌套商务表格普通行增删及字段按原 ID 回填。相邻表格、书签和锁定控件保留。[导出与嵌套表格验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.47公网/验收记录.md>)
- `0.1.47-web` 公网 Chrome 验证 Word 下载、PDF 目录跳转、预览与下载一致、版本、源码及退出。三个 A4 页面用浏览器打印后文字和渲染像素一致。发布前快照已在无公网的临时 PostgreSQL 恢复，39 个项目和 214 条有效资产引用均通过核对。原入口的两个端口仍在监听。[公网打印与备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.47公网>)
- `0.1.48-web` 修复目录生成完成后「下一步」仍禁用的问题。隔离 Chrome 从上传合成双标段文件开始，验证选定标段、确认一级目录、直接从六级目录进入全局事实，以及正文按原任务 ID 暂停、刷新和继续。导出的 Word 有六级标题，只含选定标段内容。文本模型使用模拟服务。[双标段浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.46六级技术标浏览器/README.md>)
- `0.1.48-web` 将 Word 批量转换队列和产物链接写入 PostgreSQL。隔离 Chrome 使用发布前端及同一提交构建的 API，实测服务重启后队列和选项恢复，原 PDF 和图片 ZIP 逐字节一致，待转换项沿用同一上传。Go 竞态测试覆盖文件保存失败、事务回滚及提交响应丢失后重读。旧版内存列表没有恢复记录，待转换源文件继续遵循临时上传保留期。[批量转换重启验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/批量转换验收/0.1.48服务重启/验收记录.md>)
- `0.1.48-web` 公网 Chrome 验证 Word、PDF 目录跳转和下载、浏览器打印、版本、源码和退出。在隔离环境验证 `0.1.47-web` 可在迁移后的 schema 31 启动。切换前备份恢复了 39 个项目和 221 份资产文件，215 条有效引用与文件大小和哈希匹配。原服务的两个端口均在监听。[公网验收和回滚演练](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.48公网>)
- 使用 `0.1.47-web` 隔离运行真实 Pi 和 MiloRouter `deepseek-v4.1-flash`。技术正文采用所选知识库原文独有的两项事实，Word 保留这两项事实，未选资料的标记未进入产物。空选择时旧章节关联不生成知识文件。知识条目索引属性由合成夹具预置。[技术标知识真实模型验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/技术标知识真实模型/验收记录.md>)
- 隔离环境上传含格式要求的招标 DOCX 和技术原方案，执行「完整投标文件」与「AI 基于原方案补充」。真实 Pi 与模拟模型生成并确认目录，技术章节复用原方案主题，C# 助手提取商务模版和保留两张原图，商务字段复核后合并导出。三页 PDF 显示目录、技术和商务顺序，规则表引用技术正文第 2 页。[整本投标原方案补充验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/整本投标原方案补充/验收记录.md>)
- `0.1.49-web` 的技术目录补充可选用知识库全文，一级目录以招标文件和已确认的评分及格式要求为依据。隔离实际 Pi 与模拟模型验证了等待一级目录确认时改选资料并重启，原任务继续使用启动时的快照。资料缺失或被改动时在目录扩展前停止。升级前待确认任务仍可续跑。[目录知识引用与恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/目录知识引用/验收记录.md>)
- `0.1.49-web` 公网 Chrome 验证 Word 下载、PDF 目录跳转、同源下载、三页 A4 打印、版本、源码和退出。切换前独立恢复 39 个项目和 222 份资产文件，核对 216 条有效引用。原服务两个端口仍在监听。[公网验收与恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.49公网>)
- 用 `0.1.49-web` 和真实模型联跑完整投标、原方案及知识库。四个招标一级目录顺序和内容类型正确，章节说明使用了所选知识，两个原图保留原顺序和字节，商务回填、Word 目录域和 PDF 页码引用可核对。模型将两条原方案主题合入一个技术章，目录小节断言未通过。复现了生成设置中的字数读取为零，修复后再跑结构验收。[真实模型合并导出与目录缺口](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/整本投标原方案补充/0.1.49真实模型/验收记录.md>)
- `0.1.50-web` 将已保存的总字数与小节字数传入目录规划。真实模型复跑同一混合投标样本，保留两条原方案标题并生成三个新增技术小节。所选知识进入小节描述，两张原图的顺序与字节一致，商务复核字段写入 Word。六页 PDF 中的应答页码与 Word 域缓存及 PDF 书签一致。[真实模型整本样本与核对](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/整本投标原方案补充/0.1.50真实模型/验收记录.md>)
- `0.1.50-web` 公网 Chrome 核对 Word 下载、PDF 预览与下载、目录跳转、版本、源码与退出。发布前独立恢复 39 个项目及 223 份资产文件，217 条有效引用逐项核对。原服务端口仍在监听。[公网验收与备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.50公网>)
- `0.1.51-web` 的废标项检查支持追加和单独移除招标来源。隔离 Chrome 使用发布前端及同一提交构建的 API，验证同名异文、逐份正文、刷新后 ID 保留和按份移除。技术方案复用及写入失败回滚通过 PostgreSQL 路由测试。历史版本已合并保存的正文按一个来源保留。[废标来源浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.51废标招标来源/验收记录.md>)
- `0.1.51-web` 商务模版将完整年月日占位归为一个字段，并允许按原位置省略已确认的格式编号。发布构建的 Linux OpenXmlHelper 验证硬分页、填写值、保护控件及原件保留。公网 Chrome 验证 Word、PDF 目录跳转、下载、版本、源码与退出。发布前恢复 39 个项目及 224 份资产文件，218 条有效引用通过核对。旧版在升级后的 schema 32 启动通过。[发布验收与恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.51公网>)
- `0.1.51-web` 的公网预览 PDF 用 Chrome 打印后，三页 A4 的中文文本和渲染像素一致。[打印验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.51公网/browser-print.log>)
- `0.1.52-web` 发布目录字数调整。隔离 Chrome 用合成招标文件和本地模型替身，验证刷新、重启 Go、提交自定义要求后同一任务增加技术小节并能进入全局事实。过期问题保留原目录，及时提交的答复在重启后仍有效。PostgreSQL 故障注入确认落库失败后保留已验证成稿，重启提交同一任务且没有追加模型调用。尚未生成完整产物时可能重试该次模型请求。[浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.52目录调整重启浏览器/验收记录.md>) · [重启提交记录](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.52公网/outline-commit-replay.json>)
- `0.1.52-web` 废标检查 Excel 固定四个页签，列出三类检查状态、失败原因及实际投标文件。隔离 Chrome 下载并读回未执行、已完成、失败三种状态和错别字明细。工作簿回归确认失效检查保留状态，明细留空。检查使用合成文件和本地模拟模型。[Excel 样本和核对记录](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.52废标检查Excel>)
- `0.1.52-web` 公网 Chrome 验证 Word 下载、三页 A4 PDF 预览和目录跳转、版本、源码及退出。发布前独立恢复 39 个项目与 225 份文件，逐项核对 219 条有效引用。原服务端口 `5180/8090` 仍在监听。[公网验收与备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.52公网>)
- `0.1.53-web` 修正启用整本 AI 调整后的目录操作：保留排序，阻止手动增删改，并在成功重新生成目录后清除旧调整锁。隔离 Chrome 和 PostgreSQL 验证按钮状态、排序保存、绕过页面的 HTTP 409 拒绝及重置后恢复编辑。
- `0.1.53-web` Agent 监视器失败任务详情显示数据库保存的失败原因。隔离 Chrome 与 PostgreSQL 验证同项目同用户可读取，跨项目、用户和租户不可读取，成功任务不显示陈旧错误。
- `0.1.53-web` Word 导出失败将超过 1 MiB 的完整组装 HTML 保存为服务器 LocalFS 项目资产。PostgreSQL 与 C# OpenXmlHelper 集成验证读取、重试更新、工作区复用和过期重试清理。[隔离验收记录](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.53目录监视器导出诊断>)
- `0.1.53-web` 公网 Chrome 验证 Word 下载、三页 A4 PDF 目录跳转、更新日志、源码下载和退出。发布前独立恢复 39 个项目、226 份文件及 220 条有效引用。Go API、Agent 和渲染器健康检查通过，旧端口 `5180/8090` 仍在监听。[公网验收与备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.53公网>)
- `0.1.54-web` 新增 Agent 执行监视器已登记产物下载。PostgreSQL 集成测试覆盖租户、项目、操作者、任务、产物来源、类型、删除状态和开发者模式；隔离 Chrome 下载的 DOCX 通过 ZIP 校验。Go 全量 race 测试、React Web 构建、C# 助手构建及商务表格行编辑助手集成测试通过。
- `0.1.54-web` 公网 Chrome 验证登录、版本、源码下载、整本 Word 导出和整本排版 PDF 下载。PDF 共 4 页 A4，目录页码与正文相符，点击目录项跳至第 2 页；下载的 DOCX ZIP 完整。源码归档和浏览器下载 SHA-256 均为 `18328f94974b04aa2861416880293c1797e8fe75adf3258addffe215cd5f1206`。[公网验收材料](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.54公网>)
- `0.1.54-web` 发布前备份通过隔离恢复审计：39 个项目、schema 32、227 个 LocalFS 文件、221 条有效引用均恢复，所有引用的文件大小和 SHA-256 一致。新 API、Agent、渲染器健康检查通过；旧服务端口 `5180/8090` 保持监听。

- 可研用 MiloRouter 在隔离环境完成资料解析、分析、生成 35 个叶子目录、参数提取、单节正文生成与审校。人工补注已保存，浏览器可选模板并下载带三个附表的 DOCX 与七页 A4 排版 PDF。[可研验收产物](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研全流程验收/0.1.54真实模型>)
- 知识库真实提炼写入三个候选条目，源块引用保留。三组中文搜索均命中对应条目，八项事实断言通过。[知识库验收结果](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识库真实模型验收/验收结果.json>)

- `0.1.55-web` 发布 Web 易标桌宠。发布前在隔离 PostgreSQL 恢复 39 个项目和 228 份 LocalFS 文件，222 条有效引用逐项核对长度和 SHA-256。公网 Chrome 验证插件卡片、登录、整本 DOCX 和四页 A4 PDF 下载、版本、源码与退出。源码 SHA-256 为 `346ec66137a7f8fabce157da547ab948b8232042201b1fdacd23cfe7e698a7b3`。[公网验收材料](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.55公网>)
- 真实模型验收使用合成投标和资料。已完成可研分析、目录、参数、单节正文、审校、Word/PDF 导出，知识提炼的原文引用及搜索核验，以及暗标文本复核、AI 修改和仅嵌入 PNG 中企业名称的识别。Open XML 结构检查器审计了暗标原稿和 AI 修复稿，两份 DOCX 均通过。[结构审计结果](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/暗标真实模型验收/openxml-structure-audit.json>)
- 内嵌图片暗标复核的第三次真实模型运行成功，识别仅存在于 PNG 画面的企业名并将其列为高风险问题，定位到原图。前两次真实模型尝试未通过，结果已保留。[图片复核验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/暗标真实模型验收/内嵌图片复核验收.json>)
- 易标桌宠的网页浮动面板和市场生命周期已通过隔离 Chrome、Go 与 PostgreSQL 验收，包含安装、启停、左右停靠、工作台跳转、服务重启状态恢复及卸载。[桌宠验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/桌宠Web验收/验收记录.md>)
- `0.1.56-web` 发布 Word 转换失败诊断，增加输入和输出文件摘要、缺失输入以及目录和规则页的页码回填信息。切换前的隔离恢复复核了 39 个项目、230 份 LocalFS 文件和 224 条有效引用。数据库 schema 为 32，API、Agent 和渲染服务通过健康检查，原有 `5180/8090` 继续监听。公网 Chrome 核对四页 A4 PDF 的目录跳转、整本 Word 与 PDF 下载、版本、源码校验和退出。[公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.56公网/浏览器验收.md>)
- `0.1.57-web` 发布普通商务表格静态列删除。隔离 Chrome 从整本 AI 调整提交，刷新后重新预览和导出 Word，核对三行两列、相邻正文及其他商务字段。含表单控件的表格拒绝删列。发布前恢复 39 个项目、231 份 LocalFS 文件和 225 条有效引用。[删列验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.57商务表格删列/验收记录.md>)
- `0.1.58-web` 发布整本 AI 调整中的普通商务表格静态列插入。隔离 Chrome 验证插列、刷新回读、Word 下载，以及过期原文和受保护表格的拒绝。Go race 测试用实际 Word 助手核对版式、章节范围和段落 ID。发布前恢复 39 个项目、232 份 LocalFS 文件和 226 条有效引用。公网 Chrome 核对 Word 与四页 A4 PDF 下载、目录跳转、打印入口、源码及退出。[插列验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.58商务表格插列/验收记录.md>) · [公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.58公网/浏览器验收.md>)
- 可研正文两行插图指引已还原为可编辑 Markdown 提示，并在导出的 DOCX 中生成原生单格可编辑样式框。隔离 C# OpenXmlHelper 集成测试核对前后正文顺序、提示内容、表格结构及普通技术标不受影响。
- `0.1.59-web` 发布失败小节定向重试。隔离 Chrome、Go、Pi、PostgreSQL 和 Word 验证首次生成部分失败后，可逐节重试并选填补充要求，刷新后保留其余小节状态及原方案图片。原图在 Word 中与源文件逐字节一致。发布前隔离恢复 39 个项目和 234 份 LocalFS 文件，核对 228 条有效引用的大小和 SHA-256。公网 Chrome 核对整本 DOCX、四页 A4 PDF、目录跳转、打印入口、版本、源码与退出。原服务端口 `5180/8090` 继续监听。源码 SHA-256 为 `92b47ade7d12a8f42e18bb5d32cd4e25cfb6e54b33d2d36165c4fe180b7752b9`。[小节重试验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.59定向重试失败小节/首轮正文真实生成/验收记录.md>) · [公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.59公网/浏览器验收.md>)
- `0.1.60-web` 发布四类配图编排、HTML 图片类型与布局修复、全文字数校正、默认模板入口和可研插图指引。隔离浏览器验证四种示例图与保存后的份额，Go 和 PostgreSQL 验证零配图、旧 Markdown 续接及失败小节沿用原安排。Chromium 验证修正后才登记配图，模拟模型验证字数校正可在原任务继续，并保留其图片和表格。
- `0.1.60-web` 切换前恢复 39 个项目和 235 份 LocalFS 文件，229 条有效引用通过大小和 SHA-256 核对。公网 Chrome 验证整本 DOCX 和四页 A4 PDF、目录跳转、打印、版本、源码和退出。原服务端口 `5180/8090` 继续监听。源码 SHA-256 为 `f25fbb8995aa3c20561d7129c09b28eda25a9c755758b36bfc4663aa67339b81`。[公网浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.60公网/浏览器验收.md>) · [备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.60公网/restore.log>)
- 隔离浏览器验证在模板库将「A4 图文版」设为默认后，刷新并导入新标书时，生成设置自动选中该模板。可研插图指引通过实际 OpenXmlHelper 验证为可编辑的 Word 单格表格，默认和章节边框样本均通过 Linux A4 PDF 目视检查。
- 合成 DOCX 和 PDF 混合招标下验收 DOCX、PDF 和 Markdown 原方案的导入及替换。DOCX 核对普通与嵌套表格及三个原图引用，PDF 核对章节文本，Markdown 与源文件一致。[原方案验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/不同格式混合原方案/验收结果.json>)
- 暗标真实文本 AI 复核定位合成样本中的负责人姓名，确认采购方名称无需报告。程序与 AI 结果输入签名一致，复核结果持久化后重新读取一致。[暗标验收结果](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/暗标真实模型验收/验收结果.json>)

- `0.1.61-web` 发布正文一致性审计及修复、数据表转正文、单节 AI 配图和复杂商务表格增删。隔离检查覆盖模型失败后同任务续接、按证据修改并重新核对、保留图片，以及已完成章只读。Chromium 和 OpenXmlHelper 验证新增图与原图进入小节预览及整本 Word。 隔离 Chrome 从「AI 调整小节」提交新增配图要求，使用模拟文本模型和真实 Chromium 渲染。浏览器小节预览显示新图及图注，整本 DOCX 含嵌入的 PNG，下载的一页 A4 PDF 包含同一图片和图注。两份产物均保留未调整章节。 [单节配图浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.61公网/单节配图验收.md>)商务样本验证逻辑列调整、书签、交叉引用、字段回填及 Linux A4 排版。[复杂商务 DOCX](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.61公网/complex-business.docx>) · [复杂商务 PDF](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.61公网/linux-preview.pdf>)
- 切换前在隔离数据库恢复 39 个项目和 236 份 LocalFS 文件，按大小和 SHA-256 核对 230 条有效引用。公网 Chrome 实测整本 DOCX、四页 A4 PDF、目录跳页、打印入口及退出。源码 SHA-256 为 `4f2a37a96d5f2ea2ecdb6072836f055de1170885195d11cb44e1e82160ced9da`。[公网浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.61公网/浏览器验收.md>) · [备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.61公网/restore.log>)

- `0.1.62-web` 发布正文先编排再写作、事实缺失策略、单节重新生成及商务表格行列兼容。隔离 Pi 和 Go 验证两节各 140 字、260 字的编排落库并用于写作，缺少的负责人保留「【待填写】」。PostgreSQL 验证编排后暂停时同任务复用，以及目录替换清除旧编排。Chrome 验证取消重写不发请求、确认只提交指定小节。PostgreSQL 验证失败保留旧小节，新稿通过后才替换。实际 OpenXmlHelper 验证旧式横向合并、省略首尾网格列及纵向合并数据行的增删、书签和后续字段回填。受保护的字段、书签和修订在将被删改时会明确拒绝。[单节覆盖确认](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62公网/单节覆盖确认.png>) · [隔离 Go 竞争检测](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62公网/go-race.log>)
- 切换前恢复 39 个项目和 237 份 LocalFS 文件，231 条有效引用通过大小及 SHA-256 核对。公网 Chrome 验证整本 DOCX、四页 A4 PDF、目录跳转、打印入口、版本源码和退出。原服务端口 `5180/8090` 继续监听。 [公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62公网/浏览器验收.md>) · [备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62公网/restore.log>)

- 发布版 `0.1.62-web` 在隔离 Go、Pi 和 PostgreSQL 环境用 MiloRouter `deepseek-v4.1-flash` 生成两节合成技术正文。编排各分配 200 字并按原节点保存，模型完成一致性审计，未确认的负责人使用「【待填写】」。真实 OpenXmlHelper 导出 DOCX，服务器分页 PDF 为一页 A4，两节正文及占位均可搜索。[结构验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62真实编排/真实模型正文编排.json>) · [整本 DOCX](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62真实编排/真实模型-编排后整本.docx>) · [分页 PDF](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.62真实编排/真实模型-编排后排版.pdf>)

- `0.1.63-web` 发布跨任务复用小节编排、按评分分配配图和正式导出失败留存。已启用整本调整时可修复当前导出失败，并保留原有待填章节。独立 Linux 渲染镜像自带 Chromium、字体和 Word 排版脚本，重启后通过 HTML、Mermaid 和 Word 渲染检查，公网容器无宿主机文件挂载。切换前在隔离环境恢复 39 个项目和 238 份 LocalFS 文件，按大小和 SHA-256 核对 232 条有效引用。公网 Chrome 验证整本 DOCX、四页 A4 PDF、目录跳转、打印入口、源码和退出。原服务端口 `5180/8090` 继续监听。 [浏览器验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.63公网/浏览器验收.md>) · [独立镜像](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.63公网/renderer-linux.log>) · [备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.63公网/restore.log>)

- `0.1.64-web` 补齐资信库测试资料目录导入。隔离 Chrome、PostgreSQL 和 LocalFS 核对取消后保留旧数据、导入企业档案与四类记录、刷新及原图字节。定向测试核对缺图、失效上传引用和写入失败时回滚。切换前恢复 39 个项目和 239 份文件，按大小与 SHA-256 核对 233 条有效引用。公网 Chrome 验证整本 DOCX、四页 A4 PDF、目录跳转、打印入口、源码和退出。此前 `0.1.63-web` 的 Chrome 打印 PDF 核对四页 A4 的中文文字和渲染像素。 [资信库验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识与资信验收/0.1.64资信测试数据导入/验收记录.md>) · [公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.64公网/浏览器验收.md>) · [备份恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.64公网/restore.log>) · [浏览器打印文件](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.63公网/浏览器打印.pdf>)

- `0.1.64-web` 另用已发布的 Go 二进制验证暂存上传恢复。上传合成 DOCX 后先备份，恢复 PostgreSQL 和 LocalFS 并重启后，用原上传 ID 完成导入。解析命中预期正文，下载的 DOCX 与上传原件逐字节一致。 [暂存上传恢复](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.64 暂存上传恢复/验收记录.md>)

- `0.1.65-web` 对齐资信目录图片的浏览器与服务端相对路径校验，保留图片名称原文。隔离 Chrome 验证非法路径时原资信数据保留，改正目录后重新导入并刷新，原图字节与名称一致。发布前恢复 39 个项目、240 份 LocalFS 文件，核对 234 条有效引用。公网验证整本 DOCX、四页 A4 PDF、目录跳转、打印入口、对应源码与退出。原服务端口 `5180/8090` 继续监听。 [资信目录复验](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识与资信验收/资信目录相对路径复验/验收记录.md>) · [公网验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.65公网/浏览器验收.md>) · [恢复记录](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.65公网/restore.log>)

- `0.1.65-web` 在隔离环境通过 MiloRouter `gpt-image-2` 实测。设置测试验证档案可用，随后小节调整实际生成一张 PNG。Word 正文内嵌图片与任务资产逐字节一致，PDF 包含图片和图注，未调整的小节保留。文本编排使用模拟模型。 [真实生图验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.65 MiloRouter真实生图/验收记录.md>)

- `0.1.66-web` 发布独立品牌「标书工作台」。工作台移除原官方账号、充值、模型代理、模型目录、插件市场、公告及推广入口。插件页提供本地工作台助手。公网 Chrome 检查设置、关于页、插件和登录，正常导航期间记录到零次向受检上游域名发起的请求。旧官方账户接口及 Go 内部代理接口返回 404。整本 DOCX、四页 A4 PDF、目录跳转、源码下载及退出均通过。切换前恢复 39 个项目、241 份文件，核对 235 条有效引用，原服务端口继续监听。 [独立版验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.66公网/独立版验收.md>)

- `0.1.67-web` 把工作区设置限定为所有者和管理员可见并可修改。普通成员使用同一工作区设定的模型，保留业务入口。隔离浏览器验收角色、强刷、源码、知识库、模板和退出。普通成员用管理员配置的模拟模型完成招标文件上传和解析、两章正文生成以及 Word 和 A4 PDF 导出。 [权限验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.67 管理员设置/验收记录.md>)

### 试用步骤

打开 HTTPS 工作台并登录。左上角项目选择器可进入交付时的空白「默认项目」，也可新建项目。进入「内容生成 → 投标文件」上传招标文件，按步骤完成解析、选标段、目录和正文。点「导出 Word」下载整本，在完成窗口点「预览整本排版」，用目录跳转和翻页核对同一份文件。从该窗口下载排版 PDF，或用浏览器 PDF 查看器打印。

发布验收使用的合成演示、冒烟和排版项目已从线上项目列表移除。交付清理核对了 14 个可见测试项目、4 个验收模板和 236 条测试资产索引。旧项目和资产下载的抽查返回 404，工作区保留空白默认项目和三套系统模板。清理前的 PostgreSQL 与 LocalFS 快照保留在服务器私有目录。

| 继续验收的项目 | 通过条件 |
| --- | --- |
| 原方案还原 | 模拟模型已核验原图字节、六级目录、同任务续跑和 AI 调整保图。真实模型已核对同名替换、仅沿用原目录、单节补写以及替换稿原图字节。已用合成 DOCX（嵌套与普通表格及原图）、PDF 和 Markdown 三类原方案补充覆盖，逐项核对解析器、正文和图片引用。 |
| 商务生成附表 | 缺独立应答表的纯商务样本通过真实模型生成、人工复核改值及 Linux 分页验收。混合正文页和导出位置已用隔离夹具核对。 |
| 桌面设置和开发者工具 | Agent 普通问答、分步自检、JSON 修复、多模态上传、执行监视、商务自动确认、一级目录确认与待确认重启接续、扩写替换、直接请求错误诊断和 Token 统计已做隔离验收。三种样张配图已写入 Word。MiloRouter `gpt-image-2` 通过真实设置测试、小节配图、Word 及 PDF 验收。 |
| 解析器和高级模型配置 | MinerU 轻量模式通过真实服务，精准模式通过模拟接口。真实精准接口及 MinerU 商务分标段组合待验。文本档案、Go 与 Pi 两类请求、服务商生图专用协议和 ComfyUI 已用隔离夹具验证。 |
| 账户、存储、插件 | 工作台使用本地账号。存储清理保留活跃任务和业务文件。内置工作台助手支持浮动、左右停靠、任务进度与工作台跳转。隔离 Chrome 和 PostgreSQL 已验证其安装、启停、配置、刷新、服务重启和卸载。 |
| 投标正文与导出差异 | 整本 AI 调整、导出修复和格式自检已在隔离环境验证。规则表自动编制、目录变更刷新引用、商务字段、持续会话、三种配图和普通段落增删改已发布并在隔离环境验证。普通商务表格支持静态单元格和普通数据行增删。合并起始格和多层静态单元格已通过真实助手回归。桌面整本 AI 调整可用脚本修改商务底稿。Web 已验证普通静态列插入和删除，现代及旧式横向合并、省略首尾网格列及纵向合并数据行已通过实际助手验证。导出诊断记录失败阶段、组装正文、转换文件摘要和页码回填信息。 |
| 真实模型的三条投标流程 | 合成技术标、商务标和整本投标已完成。真实模型已串联两个标段、两份同名原件、商务目录、字段预填和 Word。嵌套锁定控件及复杂底稿分页通过独立 Word 夹具验收。 |

### 功能对照与验收台账

Go 路径使用同源 `/api` 前缀。下表的「公网」指浏览器在独立 HTTPS 入口走过对应路径，「隔离」指使用独立数据及样本，模型相关步骤使用模拟服务时单独注明。

| 桌面操作 | Web 入口与 Go 路径 | 已核对结果与剩余验收 |
| --- | --- | --- |
| 进入工作区、切换项目、刷新恢复 | 左上项目选择器，`/projects/list`、`/projects/select` | 公网通过登录、项目切换和刷新。隔离 Chrome 通过新建、改名、保留及删除测试项目。16 个并发初始化请求只创建一个默认项目。 |
| 招标文件和原方案 | 选择标书，`/upload/raw`、`/technical-plan/import-tender-document`、`/technical-plan/import-original-plan-document` | 公网 API 验证 DOCX 导入，隔离验证 PDF、图片、解析路由及原图复用。逐份记录混合文件类型和真实 MinerU 结果。 |
| 招标解析、切换标段 | 招标文件解析，`/tasks/start-bid-analysis`、`/tasks/start-bid-section-extraction`、`/technical-plan/select-bid-section` | 隔离验证 AI 分支、待答问题恢复和标段切换。真实模型确认目标标段及必选项。 |
| 一级目录、六级树和全局事实 | 目录与全局事实，`/tasks/start-outline-generation`、`/tasks/confirm-outline-selection`、`/tasks/start-global-facts-generation` | 隔离验证目录确认、层级、稳定节点 ID、重启接续及目录和事实调整。真实模型核对评分项覆盖。 |
| 技术正文、进度、暂停续写 | 正文，`/content/generate`、`/tasks/pause-content-generation`、`/content/resume` | 隔离验证原任务续接、断网重连、原图、受限 HTML 与格式自检。技术标和整本投标均完成真实模型正文及浏览器下载。 |
| 商务模板、字段确认、规则表 | 正文商务复核，`/technical-plan/get-business-fill-review`、`/tasks/confirm-business-fill-review`、`/tasks/start-rule-page-compile` | 纯商务和混合标通过真实模型驱动的提取、字段复核和规则表编制。隔离模拟模型通过预填任务暂停、续跑、失败重试、手工改值和附件回填。真实模型在预设目录和来源位置下通过字段预填与附件回填。独立样本验证规则表增行、报价留给投标人。 |
| 整本、单节 AI 调整及导出修复 | 正文「整本 AI 调整」，`/technical-plan/enable-document-adjustment`、`/tasks/start-bid-document-adjustment` | 隔离浏览器验证多章改动和保留未选章节，以及持续对话、刷新恢复和项目隔离。隔离 API 验证同配置重试、商务字段和目录改动后重编规则。`0.1.27-web` 增加普通商务段落和三种配图。 |
| 单节 Word 预览与整本导出 | 正文「查看 Word」「导出 Word」和导出完成后的「预览整本排版」，`/technical-plan/preview-content-word`、`/export/word`、`/export/preview-word-pdf` | 公网三类演示的章节预览和浏览器下载均通过，整本样本的服务端分页、中文正文与目录跳转已在浏览器通过。隔离 DOCX 样本核对插图、附表、目录域及指定页码。继续核验复杂底稿组合。 |
| 可研报告 | 内容生成 → 可行性研究报告，`/feasibility-report/load-state`、`/tasks/start-feasibility-content` | 隔离浏览器覆盖导入、目录、参数、审校、续写、编辑、Word 下载和整本分页预览。Web `0.1.40` 与同版 C# 助手使用模拟模型走完四小节，核对人工修改和四页 PDF。随后用模拟模型核对已选知识资料全文、自动匹配及刷新后的正文。真实模型在隔离环境完成分析、目录、参数、单节正文、审校与导出。浏览器确认模板可选并下载七页 A4 PDF。[全流程与知识引用复跑](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/可研全流程验收>) |
| 模板设置 | 模板设置，`/templates/list`、`/templates/duplicate`、`/templates/render-preview` | 隔离验证内置复制、编辑、设默认、删除、真实服务器字体、样张和导出。全文和仅技术内容套用模板已核对首个适用分节、页眉页脚和目录缓存。 |
| 文档知识库、资信库 | 知识库和资信库，`/knowledge-base/upload-documents`、`/knowledge-base/search`、`/credential-library/load` | 隔离 Chrome 验证文件夹新建、改名、拖拽排序、刷新、删除，以及文档解析、移动和中文搜索。技术正文的已选资料引用通过模拟与真实模型验收。技术目录的已选全文及确认恢复通过真实 Pi 和模拟模型验收。资信原图写入商务 Word，暗标检查命中资信库中的公司名。[知识与资信验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识与资信验收) |
| 查重、废标、暗标 | 标书检查，`/duplicate-check/analyze`、`/rejection-check/start-check`、`/blind-check/start-check` | 隔离浏览器及真实文档夹具验证查重和检查报告、暗标修复下载。真实文本模型识别合成样本中的负责人姓名，AI 修复稿保留采购方及其他正文，仅修改目标文本。对只在合成 PNG 图像像素中的企业名，真实模型复核定位 img1 并标为高风险。隔离 Web API 复查确认选中的纸张、页边距、中文字体、字号、颜色和行距问题全部修复，原稿哈希不变，修复稿通过 Open XML 结构检查。隔离 Web API 另验证 PNG/JPEG 转灰度，已有灰度图字节、正文和原稿均保持一致。图片中识别出的文字与徽标由人工处置。[程序修复验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/暗标程序修复验收/验收记录.md>) · [图片灰度验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/暗标图片灰度验收/验收记录.md>) |
| Word 批量转换 | 其他功能 → Word 批量转换，`/dual-layer-pdf/start`、`/dual-layer-pdf/cancel` | 隔离 Chrome 双样本通过 PDF、逐页 JPG 和混合输出。0.1.34 Linux 复测取消、原条目重试、临时目录清理和下载，校验了中英文搜索和书签。另有扫描件 OCR 样本。[批量转换验收](/Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/批量转换验收/0.1.34复测/验收记录.md) |
| 插件、开发者功能、设置 | 其他功能 → 插件管理及设置，`/config/web-pet`、`/agent/monitor`、`/agent/self-check` | 公网复测桌宠卡片、版本、源码和退出。隔离 Chrome 和 PostgreSQL 验证桌宠生命周期、问答及工作台跳转，Agent 监视器的任务归属、失败原因与已登记产物下载均已验收。Web 桌宠随工作台更新。Electron 插件包只提供桌面市场信息。 |
| 部署、备份及退出 | 独立 HTTPS，`/root/get-version`、`/root/source-status` | 公网登录、退出、版本及源码校验通过。已有隔离恢复演练。升级后再验证运行时恢复和浏览器场景。 |

### 交付顺序与放行条件

正文后处理、单节配图和复杂商务编辑已合批发布。开发中运行定向检查，浏览器、Word/PDF 和备份恢复集中验证。

| 收尾项目 | 验收范围 |
| --- | --- |
| 正文后处理 | 已验收模型失败后的原任务续接、正文校核和数据表转换。单节新增配图已通过隔离 Chrome 的请求、预览、整本 DOCX 和 PDF 验收。 |
| 复杂商务底稿 | 已验证现代合并网格、书签、交叉引用及导出分页。旧式横向合并、省略首尾网格列和纵向合并数据行已通过实际助手验收。保护带字段、书签、引用和修订的编辑目标。 |
| 开发者工具收尾 | `0.1.64-web` 支持资信库测试资料文件夹导入。隔离环境通过确认、取消、数据替换回滚及刷新后原图校验。 [资信库验收](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/知识与资信验收/0.1.64资信测试数据导入/验收记录.md>) |
| Agent 产物恢复 | 隔离 `0.1.63-web` 使用带会话和已登记章节 HTML 的工作区，备份恢复 PostgreSQL、LocalFS 和 Agent 文件。恢复后再重启，监视器仍显示同一任务，下载中文文件名和 SHA-256 一致。 [验收记录](</Users/patrick/.codex/visualizations/2026/11/25/01a212cf-3512-7320-9b53-d7cfb0b6bf9d/openbidkit/投标验收/0.1.63 Agent工作区恢复/验收记录.md>) |
| 真实外部服务 | MiloRouter 真实文本及生图已通过验收。按用户确认，MinerU 精准解析作为选配，真实接口验证延后。 |

外部服务使用合成标书、独立的 LocalFS 和数据库验收。每项记录服务调用结果、任务终态和导出文件。

| 真实服务 | 启动条件和验收结果 |
| --- | --- |
| 生图 | 已通过。隔离环境完成两次真实调用，分别验证设置中的生图档案和正文小节配图。Word 关系引用的图片与原资产 SHA-256 一致，PDF 中也有图片及图注。 |
| MinerU 精准解析 | 功能已用模拟接口验收。真实接口验收按用户确认延后，启用时需 MinerU Token，以合成文件核对解析结果和混合商务标段定位。 |

| 顺序 | 工作项 | 可放行的验证结果 |
| --- | --- | --- |
| 1 | 现有 React 工作台与文件 | 登录、上传、解析、刷新恢复和下载通过浏览器验收。 |
| 2 | 投标主流程 | 技术、商务、整本三类项目各完成一次真实模型生成。多标段、六级目录、暂停续接和复核使用可复现样本。 |
| 3 | Word 和 AI 调整 | 商务与技术章节按目录合并，图片、表格、模板、规则页和页码可核对。按目录、事实、正文分别完成一次 AI 调整，导出失败后能够修复并重试。 |
| 4 | 其余菜单 | 可研、模板、知识库、资信库、各项检查、批量转换、插件和设置按下表逐项验证。 |
| 5 | 运维与恢复 | 部署重启后恢复项目和文件，使用独立备份演练恢复。逐项记录测试版本、样本、导出物与结果后关闭迁移目标。 |

### 最终验收样本

| 样本 | 从浏览器执行 | 要留存的结果 |
| --- | --- | --- |
| 技术标 | 上传含两标段和 6 级目录的脱敏招标文件，核对识别与切换。生成事实和正文，运行中刷新和暂时断网，继续原任务。修改一节后导出。 | 原标段与选中标段、任务 ID、重连前后章节进度、变更前后 DOCX。 |
| 纯商务标 | 上传含金额、勾选、择一和重复清单的招标文件。抽取模板，确认字段，替换一项资信附件，单独编制应答表后导出。 | 字段与附件确认结果，保留预印行的 DOCX，表格与页码核对记录。 |
| 整本投标 | 上传技术和商务混排的招标文件，再导入含两章节、普通图片和表格内图片的原方案。补写第二章、暂停并续跑，合并 Word。 | 两章正文、原图字节校验、商务及技术章节顺序、模板应用、目录与分页。 |
| 次要模块 | 按下方各菜单验收表各走一遍。程序检查覆盖含已知问题的夹具。模型相关模块覆盖一次成功和一次可恢复失败。 | 对应页面截图、结果文件和逐项勾验记录。 |
| 发布回归 | 使用同一 HTTPS 地址核对新旧包、重启后工作区、Agent 与渲染连通、备份恢复。 | 发布版本、源码校验值、迁移版本、恢复记录和回滚包位置。 |

模型相关验收分别记录模拟服务和真实模型的运行结果。服务器用本次导出的 DOCX 生成整本 PDF。浏览器在同一份 PDF 上完成翻页、目录跳转、表格与图片检查、页码核对和打印，可直接下载该 PDF。DOCX 文件结构另外检查标题层级和目录域，供用户继续编辑。桌面 Word 可用于兼容性抽查。默认使用本地解析，MinerU 精准解析可按需启用。

## 基线

| 对象 | 已确认的信息 |
| --- | --- |
| 服务器 Web 版 | 源码位于 `/opt/yibiao-dev/workspace`。当前 Vite 监听 `5180`，代理到 `8090` 上的 Go 服务。已确认 API、PostgreSQL、存储、事件和解析辅助进程在运行。源码中的说明以 11 月 12 日为基线，并有 11 月 14 日和 15 日的功能记录。实际功能以隔离环境的运行结果为准。 |
| 桌面版 | 以 fork 的 `7e9e850f` 为行为基线，包含官方 `3e42592b` 和 `v2.33.2`。菜单、业务流程、任务恢复和导出以该提交为准。 |
| 独立 DOCX 预览 | `client/web-preview/` 的验收范围是单份 DOCX 上传、文本块展示和最近成功结果恢复。 |

以服务器自有源码的归档作为 Web 迁移输入，保留归属和来源信息。桌面源码用于核对产品行为、类型和测试。第三方 Web 项目供参考，迁移源码来自现有服务器工作区。[桌面菜单](../client/src/app/menuConfig.ts) · [页面入口](../client/src/app/AppRouter.tsx) · [上游来源记录](../UPSTREAM.md)

## 阶段 0 · 固化源码和生产构建

1. 为 `/opt/yibiao-dev/workspace` 的源码归档留存 SHA-256、文件清单、归档时间和可取得的 Git 引用。归档保留 Go 模块、前端锁文件、数据库迁移、解析进程构建配置与说明。部署密钥、数据库内容、文档和运行日志通过单独的备份渠道管理。
2. 解包到隔离目录。按实际模块和包管理器运行 Go 测试及构建、前端按锁文件安装及生产构建，记录 Node、Go、.NET 和现有 Node 辅助进程的版本、实际命令和产物。检查前端产物能在普通浏览器使用，静态资源和 `/api` 的路径与生产部署一致。
3. 用隔离的数据和端口运行生产构建。记录原环境的服务入口、数据目录、守护方式和依赖健康检查，保留现有服务作为切换和回滚的基线。

**验收**　在解包副本构建出前端静态包与 Go 可执行文件，列出测试结果、辅助进程连接方式和数据库迁移版本。核对源码清单与归档校验值。

## 阶段 1 · 验证隔离演示

1. 使用单独的监听端口、演示数据库和 LocalFS 根目录启动生产包。通过同源地址提供页面、API 和事件连接。设置 `STORAGE_BACKEND=local` 与 `STORAGE_ROOT`，并检查上传、任务工作目录和下载均落在预期的数据卷。保留现有 PostgreSQL 结构和文件引用关系。
2. 建立功能对照表。为每项记录桌面操作、Web 页面、Go 路由、当前行为、差异、验证样本和验收结果。优先运行已有 Web 流程，核对当前源码和投标流程的入口。
3. 用合成招标样本跑通文件选择、拖放、解析、状态读取和刷新恢复。若已有模型设置与任务入口，再用测试配置跑通一项 AI 解析任务，验证请求由 Go 服务管理，页面刷新后接上原任务，错误信息能被界面展示。

**验收**　普通浏览器可打开现有 React 工作台并完成演示操作。停止并重启演示服务后，从演示数据目录恢复同一项目。记录实际运行过的功能和待补差异。

## 浏览器适配

| 现有交互 | Web 实现与验证 |
| --- | --- |
| 窗口桥接 | 保留 React 页面、状态类型和可复用组件。按 `YibiaoBridge` 的方法语义补齐 Web 适配，与 Go 已有业务路由对接。若需要兼容 `window.yibiao`，在 React 挂载前装配。Go 暴露明确的业务操作和状态码。 |
| 文件选择和拖放 | 使用浏览器的文件输入和 `File`，以 multipart 上传。Go 返回稳定文件标识，服务器用自己的工作区路径运行解析器。统一处理中文文件名、重名、多文件、取消、错误格式和失败重试。 |
| DOCX 预览与下载 | 预览接口传输 DOCX 二进制，复用 `ContentWordPreview` 的字节预览。导出确认和进度在网页显示，产物通过下载接口交付，保留导出告警及故障关联 ID。 |
| 图片与链接 | 文件系统里保留既有资源引用。浏览器渲染 Markdown、证照图和封面时使用同源媒体地址，Go 按持久化文件标识提供资源，维持原始文档与资源的对应关系。 |
| 长任务和 Agent | 持久化状态为准。先读快照，再订阅任务进度、业务局部更新、Agent 问答和导出事件。沿用服务器已有事件机制，重连时用事件游标补齐或重新读取快照。保留原有任务互斥和保存顺序。 |
| 应用设置 | 沿用浏览器的单用户入口。模型 Key 和会话凭据留在服务器，页面仅使用配置状态或替换值。分别验证保存其他字段、换 Key、清空 Key 和退出账户。 |
| 桌面窗口操作 | 文件选择和下载由浏览器完成。工作台助手以浏览器内浮动面板提供进度与快捷入口，问答、目录确认及 AI 调整复用工作台页面。Agent 监视器和自检进入网页面板。应用更新通过服务器发布，关于页显示当前版本。 |

[桌面接口](../client/src/shared/types/ipc.ts) · [文件导入页](../client/src/features/technical-plan/pages/DocumentAnalysisPage.tsx) · [Word 预览组件](../client/src/features/technical-plan/components/ContentWordPreview.tsx) · [任务服务](../client/electron/services/taskService.cjs) · [Agent 工作区](../client/electron/services/agentWorkspaceService.cjs)

## 阶段 2 · 打通投标文件主流程

1. 先复用 Web 版中可工作的上传、文档解析、模型设置和任务服务。补齐投标状态读取、文件管理、分步保存及任务事件。投标文件路径按选择标书、生成设置、招标解析、目录、全局事实、正文、导出执行。无 AI 小节的项目按桌面行为跳过全局事实。
2. 对齐全部生成设置，包括写嘛、我有方案、知识库、写多少、插图吗、怎么写、长嘛样。验证投标类型会改变解析必选项，切换标段会重建正文工作副本并重置受影响阶段，原方案引用和模板选择能跨刷新恢复。
3. 复用当前 Go 状态和任务框架，补足多级目录确认、商务模板抽取、商务字段复核、规则和页码编制、正文生成和预览。在修改目录、全局事实或模板前使用相同的失效规则，避免留下过期商务底稿和章节正文。
4. 将 Word 构建保留在服务端，用 Go 调度现有 Open XML、Node 工具链以及需要的文档渲染能力。选择一份含表格、图片、分页和目录的夹具，在 Linux 环境实际确认 `.NET 10` 辅助进程、字体和 LibreOffice 可用。渲染工具通过后台进程运行，普通浏览器访问页面。

**验收**　同一批样本分别完成技术文件、商务标、整本投标。检查目录层级、待填写项、商务模板复核、正文进度和终止状态，并下载可在 Word 打开的 DOCX。浏览器切页、刷新和主动断网重连都能恢复对应任务。对结果核验章节标题、表格、图片、目录域和页码引用。

[投标工作台](../client/src/features/technical-plan/pages/TechnicalPlanHome.tsx) · [桌面工作流与数据约定](../client/开发说明.md) · [投标导出](../client/electron/services/technicalPlanExport.cjs) · [Open XML 助手](../openxmlhelper/src/OpenXmlHelper/OpenXmlHelper.csproj)

## 阶段 3 · 补齐桌面版最新行为

按功能对照表确认 11 月 12 日之后的变更。下面列出当前已识别的关键差异和验证方法，实际已有实现的条目同样需要通过对应样本。

| 变更 | 实施与验证 |
| --- | --- |
| Markdown 正文和受限 HTML | 服务器资料中早期 Web 正文采用 Markdown。用独立的内容格式元数据保留历史正文的读取和导出，新增正文按受限 HTML 拟合桌面生成、图片、表格与节间合并规则。用同一历史样本验证升级前后可读，并对新样本核验逐节预览和整本导出。 |
| 标段与正文目录 | 多标段改为 AI 识别，覆盖 Jev 可用及不可用时的现有分支，并支持自定义 Jev 服务商配置和配置测试。用两段中文招标材料验证识别与标段切换，再用三级以上目录验证排序和小节保存。 |
| 正文 AI 调整和导出修复 | 浏览器对话连接目录、全局事实和正文任务。正文按确认后启用、存档原会话、生成新状态的规则改动。分别注入导出预检和实际转换错误，验证确认启用、修复、重新导出以及最终下载。 |
| 默认模板与表格约束 | 全局默认模板可在模板库设置，新建投标按默认值初始化。用含应答表、金额联动或留空行的样本核对商务表格及桌面规则。 |
| 模型服务与日志 | 根据基线核对官方 API 地址、账号退出、新用户与余额提示，以及非开发者日志和定期清理。用测试服务模拟成功、余额不足和退出，检查浏览器提示、配置保留和服务器日志策略。 |

[当前桌面开发说明](../client/开发说明.md) · [技术方案生成设置](../client/src/features/technical-plan/generationSettingsTabs.ts) · [导出修复验证脚本](../client/scripts/check-document-adjustment.cjs)

## 阶段 4 · 其余菜单验收

| 菜单 | 浏览器验收操作与可观察结果 |
| --- | --- |
| 可行性研究报告 | 创建项目资料并导入两份源文档。做分析、生成目录、填关键参数、生成正文，刷新恢复。修改章节并暂停、继续或补写缺失章节。用选定模板导出，核对封面、编制说明与附表选项。 |
| 模版设置 | 查看内置模版，复制后编辑并保存，验证删除与默认设置。改一项标题样式和页眉页脚，检查预览、样张下载及实际投标导出的应用结果。 |
| 文档知识库 | 新建、重命名和排序目录，上传文档并查看解析进度。移动、搜索、读取、重试和删除文档。在投标设置引用已入库样本，检查相应引用进入生成上下文。 |
| 资信库 | 保存基本资料、公司介绍、资质、员工、业绩、财务、其他资料和水印，上传并查看图片。刷新确认记录与附件，检查商务模板回填和暗标敏感词引用。 |
| 标书查重 | 上传相似与不相似的对照样本，验证元数据、目录、正文和图片四个结果页。重载后查看同一结果并核对 Excel 中的样本名称、结果与异常项。 |
| 废标项检查 | 分别上传招标文件及复用投标工作台已有招标文件，添加多份投标文件。提取条款、编辑自定义项，分别切换废标、错字、逻辑检查。核对页面及 Excel 中的预设命中结果。 |
| 暗标合规检查 | 上传含匿名性及格式问题的 DOCX，分别使用内置、自定义与抽取的预设。运行程序检查和可选 AI 复核，完成修复并下载副本，核对指定违规消失及源文件校验值。 |
| Word 批量转换 | 用两份样本分别转换 PDF、图片和两者同时输出。核对 PDF 页数、搜索文字、多级书签及图片数量。再次运行并取消，复核重试和临时产物处理。 |
| 插件管理 | 验证本地工作台助手的安装、启停、配置、刷新和重启恢复、卸载，以及浮板与问答交互。助手随工作台发布。正文调整的网页对话单独验收。 |
| 设置与开发者功能 | 核对通用、文本模型、生图模型、组件、智能体、关于六页。验证模型测试和超时、文档解析器、存储清理确认、Agent 问答、状态和诊断下载。开发者模式核对 JSON、多模态、扩写替换、版面预算和 Pi 自检。 |
| 基线占位功能 | 图片知识库、AI 评标、投标流程中的扩写改写步骤，以及开发者 Prompt 调试台、解析沙盘和导出演示页，验收其在基线中呈现的占位或示例状态。“我有方案”的导入和正文复用随投标主流程验收。 |

[页面路由](../client/src/app/AppRouter.tsx) · [定向检查脚本清单](../client/开发说明.md#验证清单)

## 阶段 5 · 部署、切换与回滚

1. 在生产前验证 Go 服务的数据目录、PostgreSQL 连接及迁移、辅助进程启动、文件大小、带中文文件名的下载和长连接。归档应用的源码、前端产物、Go 二进制与迁移版本，将进程日志与业务目录按运行配置保存。
2. 备份 PostgreSQL 和 LocalFS，做一次恢复演练并比较归档中的文件和数据库引用。生产切换前等待现有写入任务收尾，确认旧入口、旧应用版本和备份恢复步骤。启用新的 Web 入口并核对鉴权和静态资源加载。
3. 用测试项目再次检查上传、解析、模型任务、断线恢复和文件下载。保留旧入口和适配的数据库快照直到验收完成。若需切回且数据库或文件格式已变化，先保存新入口产生的数据，再按相匹配的数据库和文件备份恢复，避免让旧版本读到新状态。
4. 记录验收在浏览器内实际发生的步骤、样本、软件版本、任务终态、下载产物和已知缺口。功能状态使用通过、待验证或待实现。以浏览器完成一份完整投标 DOCX 的结果作为主流程放行依据。通过次要菜单验收后再标记对应菜单完成。
