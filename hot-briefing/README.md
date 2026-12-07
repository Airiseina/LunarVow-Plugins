# hot-briefing（多源热点简报）

纯 Go 外部插件（协议 v2.2），聚合内置板块 RSS/Atom 池、可选 NewsNow 热榜与可选 RSSHub X List。

## 1. 插件商店一键安装（推荐）

`hot-briefing` 已在 [plugin.yaml](plugin.yaml) 声明为 `managed_binary`（HTTP 被动模式），且二进制已通过 `//go:embed` 内置默认 [`config/sections.yaml`](config/sections.yaml)：

1. 在 LunarVow 管理后台 **插件管理 → 插件商店** 同步本仓库源并点击 **一键安装**。
2. 在权限确认弹窗中勾选 `pull_read`（如需手动推送图文卡片可再勾选 `push_forward`）。
3. 即使未部署 `newsnow` / `rsshub`，托管进程也会正常启动并通过内置 RSS/Atom 板块池提供 `POST /pull` 采集。
4. 若需要叠加 NewsNow 热榜或 X List，可参考下方伴生服务说明单独启动 `newsnow`（和可选 `rsshub`）。

## 2. 伴生服务（NewsNow / RSSHub）与独立 Docker Compose 部署

本目录的 `docker-compose.yml` 除插件本身外，还编排了两个可选伴生容器：

- **`newsnow`**（`ghcr.io/ourongxing/newsnow:latest`，默认端口 `4444`）：提供国内多平台热点聚合接口；
- **`rsshub`**（`diygod/rsshub:latest`，`--profile x`，默认端口 `1200`）：提供 X/Twitter List 抓取（24 小时最多请求 2 次，留空 X List ID 自动跳过）。

两种用法：
- **仅起伴生容器配合商店托管**：在同服务器执行 `docker compose up -d newsnow`（按需加 `--profile x up -d rsshub`）并接入 `lunarvow_qq` 网络；
- **完整独立容器部署（不走 `plugin-runner`）**：从 `.env.example` 复制 `.env`，保持 `PLUGIN_MODE=http`（端口 `8091`），执行 `docker compose up -d --build`，将服务以唯一别名 `hot-briefing` 接入 Bot 所在 Docker 网络，再在管理后台以 HTTP 模式发现 `http://hot-briefing:8091` 并授予 `pull_read`。
- **本地 NAT 兼容**：设 `PLUGIN_MODE=pull` 并填写 `LUNARVOW_BASE_URL` 与一次性 `LUNARVOW_PLUGIN_TOKEN`，恢复注册、30 秒心跳和北京时间本地定时。

## 3. 行为与参数说明

- **板块配置优先级**：默认读取工作目录 `config/sections.yaml`；仅在未显式传 `-config` 且默认文件缺失时回退到编译期嵌入的默认板块池。
- **`POST /pull`**：所有字段可选（`topic`、`keywords`、`limit` 默认 8 / 上限 20、`fetch_article` 默认 `false`），12 秒内返回原始公开条目（`text ≤ 2000` 字符、最多 6 个图片 URL），不调用插件模型、不下载图片。
- **手动动作**：支持 `test_sources`（免模型 Key）、`reconcile_now`（72h 送达回执核对）与 `run_now`（完整图文卡片推送，需独立配置模型 Key、`LUNARVOW_PLUGIN_TOKEN` 并授予 `push_forward`）。
- **网络代理**：信源代理 `BRIEFING_HTTP_PROXY` 与 Bot 代理 `LUNARVOW_HTTP_PROXY` 分离，`NO_PROXY` 生效。

## 4. 开发与本地测试

```sh
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
```

支持 `--once` / `--dry-run` / `--mock` / `--scheduled` / `--config` / `--env-file` / `--data-dir` / `--output`。修改根目录 `briefing/` 后在仓库根运行 `scripts/vendor.ps1`；独立离线构建说明见 [DEPENDENCIES.md](DEPENDENCIES.md)。真实 `.env`、`data/` 与历史 SQLite 文件不提交。

## 参考与致谢（Credits）

产品灵感参考 [TrendRadar](https://github.com/sansan0/TrendRadar)；本实现按功能规格以 Go 独立 clean-room 重写，未读取、复制或翻译其 GPL-3.0 源码。`trendradar_hot` 为 NewsNow HTTP 源配置别名。Compose 引用 [ourongxing/newsnow](https://github.com/ourongxing/newsnow)（MIT）与 [DIYgod/RSSHub](https://github.com/DIYgod/RSSHub)（MIT）镜像。自研代码采用仓库根目录 MIT License，第三方依赖许可证保留于 `vendor/`。
