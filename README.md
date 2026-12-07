# LunarVow 每日全网资讯（协议 v2.2）

官方插件现已统一为 **`daily-briefing` 3.0.0**：单一纯 Go 模块、单一静态二进制，内置 56 个热榜子源、官方 AI RSS、自定义 RSS/Atom/JSON 与可选搜索。无需 NewsNow、RSSHub 或任何外部伴生容器；不运行浏览器、Node.js、Python 或 curl 子进程。X/Twitter 仅保留配置和零网络占位接口。

## 商店安装

订阅地址：

```text
https://raw.githubusercontent.com/Airiseina/LunarVow-Plugins/main/plugins.json
https://github.com/Airiseina/LunarVow-Plugins/releases/latest/download/plugins.json
```

在 LunarVow「插件管理 → 插件商店」同步源，安装「每日全网资讯」，显式授予 `pull_read`。托管运行时自动注入 HTTP 端口、控制面 Bearer 和独立 `--data-dir`。打开配置面板，在「内置热榜平台」六个多选芯片组勾选信源即可。声明能力及 `recommended_grants` 不自动授权。

默认预选知乎、B站热门视频、IT之家、36氪快讯、财联社热榜、GitHub Trending、Hacker News；其他49个子源随选随用。官方 AI RSS、自定义信源和搜索可单独开启。高反爬分组默认全关，个别上游不可用时不会阻断其他源。

## 运行与配置

- HTTP 被动模式：Bot 调用 `POST /pull` 获取公开材料，使用 Bot 自己的模型总结，不需要插件模型 Key 或出站 Token。`PLUGIN_AUTO_SCHEDULE=false` 时不启动注册、心跳或本地推送定时器。
- `run_now`：立即后台生成图文简报；需要插件的远程模型配置、出站 Scoped Token 和 `push_forward` 授权。
- `test_sources`：检测启用信源，9秒总预算，支持两小时内旧缓存降级；`reconcile_now` 核对 Bot 送达回执。
- 本地/NAT：`PLUGIN_MODE=pull` 加 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_TOKEN`，保留30秒心跳、北京时间定时和命令幂等。

完整面板字段、代理分流、56个源列表与本地运行命令见 [daily-briefing/README.md](daily-briefing/README.md)。状态使用独立原子 JSON，只有 Bot 回执目标为 `confirmed` 才进入72小时送达去重；不访问主程序数据库。

旧 `cloud-briefing` / `hot-briefing` 已从商店和源码模块中移除，不自动迁移旧状态；若旧插件仍部署在 Bot，请先在面板停用后安装统一插件。本机 `hot-briefing/data/` 与真实 `.env` 不作为源码清理对象，原始私有运行数据保留。

## 开发与发布

仓库只维护两个 Go 模块：`daily-briefing` 和 `cmd/gen-store-index`，各带完整 vendor 与 SHA-256 清单。

```sh
cd daily-briefing
go test -mod=vendor -count=1 ./...
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
CGO_ENABLED=0 go build -mod=vendor .
go run -mod=vendor . --once --dry-run --mock
```

全部单测仅用本地 `httptest`；测试进程的拨号器拒绝非回环地址。mock CLI 的信源、正文、配图、模型也全部位于回环服务。支持 Windows amd64 和纯 Go Linux amd64/arm64 构建；race 测试需要支持 CGO 的工具链。

修改代码或依赖后运行 `scripts/vendor.ps1`，只刷新上述两个模块。同步修改 `daily-briefing/plugin.yaml` 和 `daily-briefing/internal/briefing/config.go` 的 `Version` 后推送 `v*` tag（例如 `v3.0.0`）；[release-store.yml](.github/workflows/release-store.yml) 测试两个模块，使用 `-X github.com/Airiseina/local-plugins/daily-briefing/internal/briefing.Version` 注入声明版本，构建两个 Linux 静态包及许可文件、校验和与索引，发布 Release；正式 tag 自动回写默认分支索引（`[skip ci]`）。手动运行需指定已存在的 tag。

```sh
cd cmd/gen-store-index
go test -mod=vendor -count=1 ./...
go vet -mod=vendor ./...
go run -mod=vendor . --root ../.. --out plugins.json
```

初始索引只列出 `daily-briefing`，`artifacts` 为空；`--dist` / `--base-url` 为实际归档计算 SHA-256 和大小。`plugins.list` 收录外部 GitHub 声明：`https://github.com/owner/repo [ref] [subdir]`，缺省 ref 读默认分支，单填子目录时用 `-` 占位。外部项读取最新稳定 Release，优先 digest、其次同名 `.sha256`；不执行外部代码或二进制。

## Credits

- HTTP 信源接口与解析结构参考 [newsnext/newsnow](https://github.com/newsnext/newsnow)（MIT），参考提交 `a9e1fc04febbf0c5c6388a43e37156478d0c2f0b`；保留 [上游许可](daily-briefing/licenses/newsnow-MIT.txt)。未引入其 Node.js 运行时或 curl 回退。
- 热点聚合产品灵感参考 [sansan0/TrendRadar](https://github.com/sansan0/TrendRadar)，未引入其运行时。
- 自研代码采用根目录 [MIT License](LICENSE)，第三方 Go 依赖许可保留在 vendor 并随发布包分发。
