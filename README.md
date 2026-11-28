# 标书工作台

标书工作台是原生 Web 投标工作区，同一工作区支持管理员与普通成员协作。浏览器负责交互，Go 服务负责文件解析、后台任务和导出。PostgreSQL 保存项目状态，服务器本地文件系统保存上传文件、会话及导出产物。Word 导出使用 C# OpenXmlHelper。

[English](README.en.md)

## 使用

从独立 HTTPS 入口用工作台账号登录。管理员在「设置」配置工作区共用的文本模型和生图模型。工作台支持标段识别、目录和技术正文生成、商务模板与资信回填、任务续接及 AI 调整，以及 Word 下载和浏览器 PDF 分页预览。可研报告、知识库、模板库、标书检查和 Word 批量转换也可在网页使用。

默认使用本地文件解析。MinerU 精准解析可按需配置。

## 部署和发布

部署方构建并更新服务器上的 Web 静态文件、Go API 和辅助进程。用户刷新浏览器即可加载已发布版本。「设置 → 关于」显示当前版本、更新日志和对应源码。

- [Web 开发交接与本地启动](web/开发交接.md)
- [Web 部署说明](web/yibiao-web/deploy/README.web.md)
- [功能对照与验收](docs/web-migration-plan.md)

## 许可证和作者归属

项目基于 OpenBidKit 开源项目开发，遵循 GNU Affero General Public License v3.0。原作者归属及版权见 [NOTICE](NOTICE)。完整许可证见 [LICENSE](LICENSE)。
