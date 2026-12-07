# LunarVow 官方插件商店与 Go 外部插件（协议 v2.2）

本仓库既是 **LunarVow 插件商店默认源**，也包含基于 `github.com/Airiseina/LunarVow/sdk/external` 开发的官方纯 Go 外部插件。插件默认以 **HTTP 被动模式（`managed_binary`）** 运行：Bot 在自主上网调度窗口调用 `POST /pull`，插件只采集公开素材，由 Bot 面板已配置模型统一总结、记忆与分享——**插件无需模型 Key，也无需出站 Token**。

| 插件 ID | 目录 | 运行形态 | 功能与信源 | 外部伴生依赖 |
| --- | --- | --- | --- | --- |
| `cloud-briefing` | [cloud-briefing](cloud-briefing/README.md) | `managed_binary` | RSS/Atom、热榜 JSON、可选 Brave/OpenSERP 搜索 | 无 |
| `hot-briefing` | [hot-briefing](hot-briefing/README.md) | `managed_binary` | 板块 RSS/Atom 池（内置默认配置）、NewsNow 热榜、可选 RSSHub X List | 可选 `newsnow` / `rsshub` |

---

## 1. 插件商店一键安装（推荐）

LunarVow（含迁移 `00002_plugin_store.sql` 与伴生 `plugin-runner`）已预置本仓库作为默认商店源，以下两个地址在发布正式 `v*` tag 后均指向包含完整产物与 SHA-256 的索引：

```text
# 默认分支索引（LunarVow 预置默认源，正式 tag 发版后自动回写）
https://raw.githubusercontent.com/Airiseina/local-plugins/main/plugins.json

# 最新正式 Release 资产直链
https://github.com/Airiseina/local-plugins/releases/latest/download/plugins.json
```

1. 在 LunarVow 管理后台进入 **插件管理 → 插件商店**，点击 **同步商店**（国内网络可在「商店源管理」配置下载加速前缀）。
2. 选择 `cloud-briefing` 或 `hot-briefing`，点击 **一键安装**，在两步确认弹窗中核对并勾选管理员实授能力（推荐 `pull_read`；声明能力与推荐项均不会自动提权）。
3. `plugin-runner` 自动下载对应平台（`linux/amd64` / `linux/arm64`）静态包、校验 SHA-256、拉起隔离进程并反代接入；随后可直接在面板 `SchemaForm` 中热调配置、测试信源或一键升级/启停/卸载。

---

## 2. 可选伴生服务与本地 NAT `pull` 模式

若需要为 `hot-briefing` 配套启动 `newsnow` / `rsshub` 伴生容器，或在不启用 `plugin-runner` 时独立运行：

- **`hot-briefing/docker-compose.yml`**：除插件本身外，还编排了 `newsnow` 与 `--profile x` 可选 `rsshub` 服务；即便 `hot-briefing` 已通过商店由 `plugin-runner` 托管运行，仍可单独执行 `docker compose up -d newsnow` 为其提供国内热榜 API。
- **`cloud-briefing`**：无外部伴生依赖，已移除冗余的 Docker 编排文件，推荐直接通过插件商店一键安装，或在本地直接运行 Go 二进制。
- **本地电脑 / NAT `pull` 兼容**：设置 `PLUGIN_MODE=pull` 并填写 `LUNARVOW_BASE_URL` 与一次性 `LUNARVOW_PLUGIN_TOKEN`，即恢复注册、30 秒心跳和北京时间本地定时；HTTP 模式仅在显式设 `PLUGIN_AUTO_SCHEDULE=true` 且提供出站 Token 时启用自定时循环（默认 `false`）。

---

## 3. 协议 v2.2 与运行行为

- **主动拉取（`POST /pull`）**：接收可选 `topic`、`keywords`、`limit`（默认 8、上限 20）、`fetch_article`（默认 `false`），12 秒内返回精简原始公开条目，不调用插件模型、不下载图片、不推送 QQ；Bot 限时 15 秒、响应上限 1 MiB，按稳定 `idempotency_key` 幂等写入 `bot_life_feeds`。
- **手动简报推送（`run_now`）**：管理员在面板手动触发完整简报卡片时，才需要单独配置 `LUNARVOW_PLUGIN_TOKEN`、插件远程模型并独立授予 `push_forward`。`test_sources` 无需模型 Key 或出站 Token。
- **`hot-briefing` 配置嵌入**：二进制通过 `//go:embed` 内置默认 `config/sections.yaml`；优先读取工作目录 `config/sections.yaml`，仅在未显式传 `-config` 且默认文件缺失时平滑回退到嵌入配置。

---

## 4. 发版、索引生成与收录外部仓库

### 发布新版本（GitHub Actions）
1. 同步更新对应插件的 `plugin.yaml` 与 `briefing/config.go` 中的 `Version`，运行 `scripts/vendor.ps1` 同步 vendor，提交源码。
2. 推送 `v*` tag（如 `git tag v2.2.0 && git push origin v2.2.0`）。
3. [`.github/workflows/release-store.yml`](.github/workflows/release-store.yml) 会自动执行 4 个模块的 `-race` 测试与 `go vet`（含 `Manifest().Version == plugin.yaml` 校验）、通过 `-ldflags -X` 注入版本并静态交叉编译 `linux/amd64` 与 `linux/arm64`、打包 `.tar.gz`（`hot-briefing` 同包打入 `config/sections.yaml`）与 `.sha256`、生成带完整产物和指纹的 `plugins.json` 上传至 Release，并将已发布索引自动回写至默认分支（带 `[skip ci]`）。手动 `workflow_dispatch` 重跑仅更新 Release，不回写默认分支。

### 本地生成目录索引
```sh
cd cmd/gen-store-index
go run -mod=vendor . --root ../.. --out plugins.json --repo https://github.com/Airiseina/local-plugins
```
- 仓库初始 `plugins.json` 仅含元数据（`artifacts: {}`）；配合 `--dist <产物目录> --base-url <Release基址>` 可计算实际 SHA-256 与文件大小。
- [`plugins.list`](plugins.list) 用于收录其他公开 GitHub 插件仓库（格式：`https://github.com/<owner>/<repo> [git-ref] [subdir]`，留空 ref 读默认分支，只填子目录用 `-` 占位）。索引工具会读取对方仓库的 `plugin.yaml` 及 `/releases/latest` 正式资产与 SHA-256（未发正式 Release 时保留元数据且 `artifacts: {}`），不下载也不执行外部二进制。

---

## 5. 开发与验证

仓库包含 4 个独立 Go 模块：`briefing/`（共享引擎）、`cloud-briefing/`、`hot-briefing/` 与 `cmd/gen-store-index/`，各自带完整 `vendor` 与 `vendor.sha256` 校验清单，支持离线独立构建（详见各目录 `DEPENDENCIES.md`）。

- 修改 `briefing/` 或更新 SDK 后，在仓库根目录执行 `scripts/vendor.ps1` 刷新各模块 `vendor` 与 `vendor.sha256`。
- 4 个模块分别运行：
  ```sh
  go test -mod=vendor -race -count=1 ./...
  go vet -mod=vendor ./...
  ```
- 真实 `.env`、`data/` 与历史 SQLite 文件已被 `.gitignore` 忽略，切勿提交；自研代码采用根目录 [MIT License](LICENSE)，第三方依赖许可证完整保留于各模块 `vendor/`。

---

## 参考与致谢（Credits）

- 热点聚合产品灵感参考 [sansan0/TrendRadar](https://github.com/sansan0/TrendRadar)。`hot-briefing` 按功能规格以 Go 独立 clean-room 重写，未读取、复制或逐行翻译其 GPL-3.0 源码；`trendradar_hot` 仅为兼容配置类型名，通过 NewsNow 公开 HTTP API 取数。
- 可选容器编排引用 [ourongxing/newsnow](https://github.com/ourongxing/newsnow)（MIT）和 [DIYgod/RSSHub](https://github.com/DIYgod/RSSHub)（MIT）镜像，未复制其源码。
