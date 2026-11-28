# 标书工作台 Web 版

本目录包含 React 前端、Go 服务、C# OpenXmlHelper、Pi Agent 和 Chromium 渲染进程。运行时从浏览器使用 React 工作台，文档和导出产物存于服务器，项目和任务状态存于 PostgreSQL。

- [开发交接与本地启动](开发交接.md)
- [部署说明](yibiao-web/deploy/README.web.md)
- [桌面功能对照与验收计划](../docs/web-migration-plan.md)

Web 源码来自现有 Web 工作区，桌面行为对照以 `7e9e850f` 为基线。`client/electron/` 内保留前端及服务器复用的代码和桌面行为参考文件。
