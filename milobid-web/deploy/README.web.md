# MiloBid Web 工作台部署

这套 Compose 从仓库根目录构建 React 静态页面（含 `client/public` 与品牌资源）、Go API、C# OpenXmlHelper 和两个 Node 进程。Go 在同一容器中通过标准输入输出调用 C# 助手。PostgreSQL 17 保存项目、多方案文稿（`bid_documents`）、评标与商业化运营数据，LocalFS 保存上传与导出文件。Go 和 Agent 共用任务目录，Chromium 渲染进程使用独立容器（负责 Mermaid/HTML 配图、施工图件高清渲染与 Word 排版测量）。

## 初次启动

在仓库根目录（包含 `client/`、`openxmlhelper/` 和 `milobid-web/`）运行以下命令。外部入口使用 HTTPS。示例的回环端口为 `18452`，已有服务占用时可设置 `MILOBID_WEB_PORT`。

```sh
export MILOBID_PUBLIC_URL=https://bid.example.com
export MILOBID_WEB_PORT=18452
export MILOBID_SECRET_DIR="$HOME/.config/milobid-web/private"

install -d -m 700 "$MILOBID_SECRET_DIR"
(
  set -C
  umask 077
  for name in postgres_password jwt_secret secrets_key bootstrap_admin_password agent_internal_token; do
    openssl rand -hex 32 > "$MILOBID_SECRET_DIR/$name" || exit 1
  done
)
chmod 0444 "$MILOBID_SECRET_DIR"/{postgres_password,jwt_secret,secrets_key,bootstrap_admin_password,agent_internal_token}

docker compose -f milobid-web/deploy/compose.web.yml config --quiet
docker compose -f milobid-web/deploy/compose.web.yml up -d --build --wait
curl -fsS "http://127.0.0.1:$MILOBID_WEB_PORT/health/ready"
docker compose -f milobid-web/deploy/compose.web.yml exec -T api curl -fsS http://agent:7070/health
docker compose -f milobid-web/deploy/compose.web.yml exec -T api curl -fsS http://render:7071/health
docker compose -f milobid-web/deploy/compose.web.yml exec -T agent test -w /var/lib/milobid/agent
```

Compose 从宿主机私有目录挂载运行时密钥。目录权限 `0700` 限制宿主访问，文件对容器进程可读。已有安装直接复用原密钥。首次登录使用 `admin@local` 和 `bootstrap_admin_password` 文件中的密码。所有者和管理员可在设置页配置默认文本模型、最多 20 条独立模型预设（API Key 加密落库）、生图模型、商业化额度/解锁开关与 SMTP 成品邮件发信参数。每个账号独占一个工作区。普通用户可使用本工作区已有的配置，无权进入「设置」，也不会继承管理员的模型或密钥。

### 暗标图片复核

需要检查投标 Word 文档的图片画面时，在设置的文本模型配置中开启「支持多模态」。文本模型的 OpenAI 兼容接口需要支持图片输入和流式工具调用。暗标 AI 复核会按需读取 Word 内嵌的 PNG 或 JPEG，并通过同一文本模型接口识别画面中的文字和投标人信息。其他图片格式由人工核对。应用继续使用现有的 Web 端口和 Agent 内部回调。

## HTTPS 入口

将现有 HTTPS 入口转发至 `http://127.0.0.1:18452`，保留请求路径。代理应转发 `Authorization`，关闭响应缓冲并允许至少 600 秒的长请求。上传大小至少为 200 MB。当前浏览器的事件和下载请求使用查询参数传递访问令牌，外层代理的访问日志应省略查询参数。单人部署可将 HTTPS 入口限制在私有网络。

OpenResty/Nginx 的位置配置可采用以下形式，TLS 与域名配置由站点负责。

```nginx
location / {
    proxy_pass http://127.0.0.1:18452;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_read_timeout 600s;
    proxy_buffering off;
    proxy_request_buffering off;
    client_max_body_size 200m;
    access_log off;
}
```

## 独立工作区迁移

Go API 启动时自动应用 [迁移 00040](../internal/db/migrations/00040_personal_workspaces.sql)。从多人共用工作区的版本升级时，先确认以下事项。

1. **升级前核对旧工作区的数据归属**，备份数据库和文件卷，并确认备份可读。登录邮箱去除首尾空格并忽略大小写后须全局唯一。有重名账号时，先确认账号归属和新邮箱，否则唯一索引会创建失败。
2. **确认谁保留原工作区**。默认工作区优先保留给 `admin@local`。其余情况下，所有者优先于管理员，管理员优先于普通用户。同一优先级按创建时间和用户 ID 排序。其他账号各自进入新工作区，原密码和角色保留。历史项目、文稿、文件和自定义配置留在原工作区。服务为启用的工作区安装系统模板。
3. 迁移会撤销已移动账号的旧刷新会话。后端逐次核对账号、工作区和角色，原工作区的访问令牌不能继续使用。刷新网页后用邮箱和密码登录即可。
4. **上线后核对** `/health/ready`、`/api/public/bootstrap` 和实际部署的 Git 提交。生产环境应关闭演示登录旁路。使用两个账号分别登录，核对 `/api/auth/me` 返回的 `tenantId` 不同，再检查各自的项目列表、系统模板和设置入口。跨工作区回归使用[独立测试库](../../开发交接.md#独立工作区回归)。

**回滚前请注意**，`00040` 的 Down 只移除两个唯一索引，不合并工作区、不恢复原关联或旧会话。切换旧镜像也不会还原这些数据。若需回到迁移前的状态，先保存升级后的新增数据，在独立环境验证数据库、文件卷及原密钥的恢复结果后再切换。

## 更新和备份

- Web 版本由工作台管理员构建并切换服务器的 React 静态文件、Go API、文档引擎及辅助进程。浏览器下次打开或刷新时加载新版本。版本号、更新日志和对应源码在「设置 → 关于」查看。
- 日常更新使用同一 Compose 项目和密钥目录重建镜像。Go 启动时应用数据库迁移，跨版本更新前先备份。
- 构建发布包时用 `MILOBID_WEB_VERSION` 设置浏览器和 Go API 的版本标识。切换前检查 API 到 Agent 与渲染进程的连通性，以及两个进程使用的 Agent 工作区路径。
- 服务器的分版本发布脚本从当前源码构建 `milobid-migration-render:<版本>` 镜像。镜像包含 Chromium、Mermaid、Word 排版测量脚本和 Node 依赖。保留上一版的容器、镜像及其挂载文件，供应用版本回滚。
- 发布构建应准备同版本的源码归档，包含源码、许可、依赖锁文件和构建脚本。排除密钥、运行数据、备份及浏览器测试缓存。将归档只读挂载到 API 容器，设置 `MILOBID_SOURCE_ARCHIVE_PATH` 为容器内的文件路径。「设置 → 关于」会提供已部署版本的下载入口。
- 备份 PostgreSQL、`app_storage` 和 `agent_workspace`。恢复后用原 `secrets_key` 解密已保存的模型密钥。
- `docker compose -f milobid-web/deploy/compose.web.yml logs api agent render` 可查看模型、OpenXmlHelper 和 Chromium 的启动状态。
- Compose 对各服务的 Docker 日志启用大小轮转，单个文件上限为 20 MB，最多保留 4 个文件。
- 验收时登录并导入一份脱敏 DOCX，确认能读取 Markdown，再保存一章合成正文并下载 Word。
