# 鱼鱼找鸡（fish-chicken）

纯 Go 的 LunarVow external protocol **2.3** HTTP `chat_tool` 插件。无需浏览器、Python、Node 或插件侧 LLM 密钥；只依赖 Go 标准库与随包固定的 LunarVow external SDK。

## 安装与授权

在插件商店安装 `fish-chicken` 后，由管理员明确授予 **chat_tool** 能力。商店描述中的 `recommended_grants` 故意为空，安装不会自动授予聊天能力。群聊与私聊均可发送 `#这是什么鸡` 或 `#这是哪只鸡` 并附原图；回复引用原消息。

```powershell
go build -mod=vendor -trimpath -o fish-chicken.exe .
./fish-chicken.exe --data-dir ./data
```

Linux 静态编译：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=vendor -trimpath -ldflags="-s -w -X main.Version=1.0.0" -o /tmp/fish-chicken .`（也支持 arm64）。要求 Go 1.26；日常构建和测试使用已固定的 `vendor`，无需旁边的 SDK 源码目录。`vendor.sha256` 可逐文件验证；更新 vendor 时须确保替换目录是含 `ChatToolRequest` 的协议 2.3 SDK，然后运行仓库 `scripts/vendor.ps1`。仓库中的相对替换路径是 `../../LunarVow/sdk/external`，不能提交机器专属绝对路径。

如果相邻 SDK 仍是旧协议，可从仓库根目录执行 `./scripts/vendor.ps1 -Modules fish-chicken -FishChickenSdkPath <协议2.3的sdk/external目录>`。脚本临时替换来源目录、生成 vendor 后恢复相对路径，再计算校验值；默认来源缺少 chat-tool 类型时会在改写 fish-chicken 前拒绝执行。

## 运行参数

- 数据目录：`--data-dir`，回退 `PLUGIN_DATA_DIR` → `DATA_DIR` → `./data`。
- 监听地址：`PLUGIN_SERVER_HOST` → `HOST` → `127.0.0.1`；端口 `PLUGIN_SERVER_PORT` → `PORT` → `8090`。
- HTTP Bearer：`PLUGIN_SERVER_BEARER_TOKEN` → `BEARER_TOKEN`。通过宿主注入，避免在 shell 历史或源码中放实际密钥。
- 仅运行 HTTP 模式。SIGINT / SIGTERM 会取消请求并关闭服务。使用 Go 64 MiB 软内存目标，为 5 MiB 图片的 base64 解码和 multipart 上传留出空间；缓存除了条数还有 2 MiB 序列化数据上限，避免长 URL 导致空闲内存持续增长。搜索期间图片与 JSON 会产生短时额外分配。

## 配置

在 LunarVow 插件管理页填写配置（通过 `/config` 同步，运行中的搜索保留自己的快照）。配置不会写入插件状态文件。

| 配置 | 默认值 | 用途 |
| --- | --- | --- |
| `engines` | `saucenao,tracemoe,iqdb` | 可选加上 `lens_api`；空列表暂停搜索 |
| `search_interval_sec` | 20 | 所有用户搜索严格串行；前一次搜索结束后至少等待此间隔才开始下一次，同一次搜索的不同引擎间不额外等待 |
| `per_user_cooldown_sec` / `max_queue` | 15 / 3 | 同用户冷却与最大等待人数（不含正在执行的一次） |
| `quota_per_user_day` / `quota_global_day` | 25 / 300 | 按北京时间日期计数；真正开始的一次搜索计 1，与启用引擎数无关 |
| `cache_enabled` / `cache_days` / `cache_max` | true / 30 / 500 | 图片 SHA-256 + 排序去重的引擎集合 + `v1`；TTL 和最旧条目淘汰 |
| `max_accounts` | 3 | 最多展示的账号/出处数 |
| `strict_consensus` | true | 优先按不同引擎数、再按独立候选命中数选取姓名；仅单引擎时保留一致或明显多数姓名，冲突平票时隐藏姓名；画作、图库与动画不参与投票 |
| `drop_weak_pixiv` / `pixiv_min_similarity` | true / 0.8 | 过滤低相似度画作/图库候选 |
| `tracemoe_min_similarity` | 0.88 | 动画匹配最低相似度 |
| `proxy_url` | 空 | HTTP / HTTPS / SOCKS5 / SOCKS5H 代理；空值直连，不读取系统代理环境变量 |
| `saucenao_api_key` | 空 | 建议配置免费 SauceNAO key；未配置时仍可尝试无 key 查询 |
| `lens_provider` / `lens_api_key` | serpapi / 空 | 可选 `serpapi` 或 `searchapi`，仅 `lens_api` 使用，可能产生提供商费用 |
| `temp_upload_enabled` | false | 开启后 Lens 先上传原图至 litterbox 并设置 `time=1h`；请自行评估图片隐私 |

Lens 默认直接使用宿主传来的 HTTPS `image_url`。若只有 base64 而没有公网 HTTPS 原图 URL，Lens 返回非致命提示；其他引擎仍可查询。开启临时上传后会优先上传原图获取 1 小时地址，图片会交给外部服务处理，过期由该服务负责。其他引擎均通过 multipart 上传图片。每张图片最大 5 MiB；原图可由宿主提供 base64（推荐），或从公网 HTTPS 地址下载，不跟随重定向。通过代理下载时 DNS 解析与公网出口边界还需由管理员的代理保障。

缓存命中立即回复，跳过冷却、队列与配额；队满或排队取消不占配额。真正执行的搜索即使遇到 403、429、5xx、网络失败或超时也消耗配额，且任何启用引擎降级都会禁止缓存这次结果。状态在 `state.json` 中以同目录临时文件、0600 权限、fsync 和原子 rename 写入；命令幂等状态另存 `commands.json`。文件系统若不能保存状态则拒绝上游查询。

优先输出可识别的 exact 结果，再作账号去重和姓名共识。Twitter/X、微博、哔哩哔哩、Instagram、Pixiv 与常见图库/动画出处均可识别。所有展示链接将 `.` 替换为 `点`、`:` 替换为 `冒号`，最多 2 个相关链接，过滤广告/追踪/静态资源地址；使用时需手工还原链接。

管理页“测试引擎连通性”只发送有界超时的 HEAD 请求，不发送图片或 API key，不调用付费识图。HTTP 403/401 说明网络已连通，不表示识图鉴权成功。日志只输出固定提示并附带 SDK 环形日志脱敏，启动与每次配置更新都登记密钥及代理凭据；不记录请求正文、原图、上游响应或原始网络错误。

## 验证

```text
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
```

全部测试使用本地 `httptest`，不发起外网请求。Windows 的 race 测试需 amd64 Go 目标与可用的 C 编译器。生产 Linux 二进制用 `CGO_ENABLED=0`，无需 C 运行时。
