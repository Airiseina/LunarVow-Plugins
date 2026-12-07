# cloud-briefing（云端公开简报）

纯 Go 外部插件（协议 v2.2），聚合面板配置的 RSS/Atom、热榜 JSON 与可选 Brave/OpenSERP 搜索，无外部伴生容器依赖。

## 1. 插件商店一键安装（推荐）

`cloud-briefing` 已在 [plugin.yaml](plugin.yaml) 声明为 `managed_binary`（HTTP 被动模式）：

1. 在 LunarVow 管理后台 **插件管理 → 插件商店** 同步本仓库源并点击 **一键安装**。
2. 在权限确认弹窗中勾选 `pull_read`（如需手动推送图文卡片可再勾选 `push_forward`）。
3. 安装完成后直接打开插件配置抽屉（`SchemaForm`）维护 RSS/热榜信源与关注主题，点击 **检测信源连通性（`test_sources`）** 验证；Bot 会在自主上网调度窗口自动调用 `POST /pull` 采集并总结。

> 托管运行时由 `plugin-runner` 自动注入 `PLUGIN_MODE=http`、`PLUGIN_AUTO_SCHEDULE=false`、随机本地端口与独立 Bearer Token，并挂载跨版本持久化 `--data-dir`，无需手配 `.env` 或单独起容器。

## 2. 可选：本地二进制 / NAT `pull` 模式运行

如未启用 `plugin-runner`，可直接在本目录构建并运行纯 Go 静态二进制（`go build -mod=vendor .`）：

1. **独立 HTTP 模式**：从 `.env.example` 复制 `.env`，保持 `PLUGIN_MODE=http`（默认监听 `8090`），运行 `./cloud-briefing --env-file .env --data-dir ./data`，在管理后台 HTTP 接入并授予 `pull_read`。
2. **本地 NAT 兼容**：设 `PLUGIN_MODE=pull` 并填写 `LUNARVOW_BASE_URL` 与一次性 `LUNARVOW_PLUGIN_TOKEN`，即恢复注册、30 秒心跳与北京时间自定时。

## 3. 行为与参数说明

- **`POST /pull`**：所有字段可选（`topic`、`keywords`、`limit` 默认 8 / 上限 20、`fetch_article` 默认 `false`），12 秒内返回原始公开条目（`text ≤ 2000` 字符、最多 6 个图片 URL），不调用插件模型、不下载图片。
- **手动完整简报（`run_now`）**：触发图文合并转发卡片时才需要配置 `LLM_BASE_URL`/`LLM_API_KEY`/`LLM_MODEL`、`LUNARVOW_PLUGIN_TOKEN` 并授予 `push_forward`。
- **网络代理**：信源代理 `BRIEFING_HTTP_PROXY` 与 Bot 代理 `LUNARVOW_HTTP_PROXY` 独立配置，支持 `NO_PROXY`；`SEARCH_API_URL` 留空则关闭搜索信源。

## 4. 开发与本地测试

```sh
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
```

支持命令行参数 `--once` / `--dry-run` / `--mock` / `--scheduled` / `--env-file` / `--data-dir` / `--output`（`--mock` 全回环离线验证）。修改根目录 `briefing/` 后在仓库根运行 `scripts/vendor.ps1`；独立离线构建说明见 [DEPENDENCIES.md](DEPENDENCIES.md)。
