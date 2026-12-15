# LunarVow-Plugins

本项目为 [LunarVow](https://github.com/Airiseina/LunarVow) 的配套插件仓库，用于存放与发布 LunarVow 配套插件。

[`daily-briefing` 3.3.0](daily-briefing/README.md) 适配 LunarVow 协议 v2.4：插件自行采集资讯、维护编辑提示词、并发分批与全局归并、组装 QQ 图文转发卡片，通过宿主 `llm_digest` 复用面板模型，再通过 `push_forward` 推送。云端托管、容器与本地运行均无需另配模型 API Key；Runner/Compose 自动注入 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN`。在面板授予 `llm_digest` / `push_forward`，通过通用定时动作触发 `run_now`；Bot 按需拉取素材可另授予 `pull_read`。

各 Go 模块使用独立 vendor 快照，离线构建使用 `-mod=vendor`。刷新 SDK 可运行 `./scripts/vendor.ps1 -SdkPath <LunarVow/sdk/external>`；仍兼容 `-FishChickenSdkPath` 单独覆盖。发布 CI 生成真实 release 产物后刷新商店索引与 SHA-256，当前索引的旧产物记录不代表 3.3.0 已发布。

## 开源许可

本项目采用 [MIT License](LICENSE) 开源。
