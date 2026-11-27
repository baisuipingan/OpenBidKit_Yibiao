# 标书工作台

标书工作台是面向单用户的原生 Web 投标工作区。浏览器负责交互，Go 服务负责文件解析、后台任务和导出。PostgreSQL 保存项目状态，服务器本地文件系统保存上传文件、会话及导出产物。Word 导出使用 C# OpenXmlHelper。

[English](README.en.md)

## 使用

从独立 HTTPS 入口用工作台账号登录。在「设置」配置自己的文本模型和生图模型，再上传招标文件。工作台支持标段识别、目录和技术正文生成、商务模板与资信回填、任务续接及 AI 调整，以及 Word 下载和浏览器 PDF 分页预览。可研报告、知识库、模板库、标书检查和 Word 批量转换也可在网页使用。

默认使用本地文件解析。MinerU 精准解析可按需配置。

## 部署和发布

部署方构建并更新服务器上的 Web 静态文件、Go API 和辅助进程。用户刷新浏览器即可加载已发布版本。「设置 → 关于」显示当前版本、更新日志和对应源码。

- [Web 部署说明](yibiao-web/deploy/README.web.md)
- [功能对照与验收](docs/web-migration/feature-matrix.md)

## 许可证和作者归属

项目基于 OpenBidKit 开源项目开发，遵循 GNU Affero General Public License v3.0。原作者归属及版权见 [NOTICE](NOTICE)。完整许可证见 [LICENSE](LICENSE)。
