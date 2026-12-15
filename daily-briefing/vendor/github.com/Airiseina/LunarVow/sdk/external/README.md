# LunarVow 外部插件 SDK

独立模块 `github.com/Airiseina/LunarVow/sdk/external`，Go 1.26，零第三方依赖。独立仓库可用 `require github.com/Airiseina/LunarVow/sdk/external v0.1.0` 和 `replace github.com/Airiseina/LunarVow/sdk/external => /path/to/LunarVow/sdk/external` 引入；发布 `sdk/external/v0.1.0` tag 后可移除 replace 并远程 go get。未发布时请使用经过校验的 vendor 快照，以支持独立 Docker 构建。

设置 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN` 后运行 `go run ./examples/pullbasic`。面板授予 `life_feed`，点击 refresh，原始素材即交给云端总结；插件无需模型 Key。

`Runner.Run` 启动注册、30 秒心跳、热配置、日志与命令回执。`OnConfigChange(Sync)` 同时可读 enabled 和授权；停用时继续心跳。StateFile 默认 `./.lunarvow-plugin-state.json`，请挂载持久目录，每个插件使用独立文件。执行结果先原子保存再回报，重启收到相同 ID 会重用结果；副作用完成到状态写入之间的崩溃不能保证恰好一次，业务请求应使用命令 ID 作为幂等键。

HTTP 模式使用 `Runner.Handler()`，可通过 `http.StripPrefix("/plugin", runner.Handler())` 挂载。BearerToken 是管理员配置的出站服务 Token，与 Client 使用的插件 Token 分开。配置变更回调和命令串行调用，回调内不应递归调用 Runner。

RingLogHandler 包装 slog 下游，仅保留 INFO+ 最近15行/每行300字符；Token和嵌套 secret 字段自动登记，少于4字符的值忽略。HasCapability 读取最近同步的管理员实授能力。RequestProfileAction 已接通云端服务端，需管理员实授profile_write；chat_tool 用于已授权的HTTP聊天指令工具。

`RequestProfileAction(ctx, ProfileAction{Action:"set_self_longnick", Params:map[string]any{"longNick":"今天听点爵士"}, DedupKey:"signature-20261206"})` 返回202的action_id JSON。插件只提交请求，云端统一执行频控/熔断与头像视觉审核；赞评必须是≥60分QQ好友且延迟5–40分钟。参数与边界见[原生Action契约](../../docs/napcat-actions.md)。

验证：`go test -race -count=1 ./...`、`go vet ./...`。testdata/protocol JSON 同时供服务端测试对拍。

OnSync(ctx, Sync) 在每次成功注册/心跳后调用（锁外），可用于送达核对；OnConfigChange 仍仅在配置/启用状态变化时调用。HTTP 命令结果持久化标记 origin=http，不会进入 pull 回执队列；业务调用前先落防重状态，崩溃后须发新命令。


协议 v2.2：CapPullRead 声明 Bot 主动读取能力，和 pull 模式的心跳方向不同。管理员需明确授权 pull_read；Manifest声明不会自提权。HTTP插件可不创建 Client、不运行 Runner.Run，只挂载 Runner.Handler并实现 HandlePull(ctx, PullRequest)(PullResponse,error)。业务配置快照在回调中取得，SDK释放锁后才调用，配置更新不会等待外网采集。

POST /pull 接受 {} 或 topic/keywords/limit/fetch_article，沿用 BearerToken鉴权、4MiB请求上限、停用409、无回调404；宿主HTTP调用上限5分钟，自主上网预算可能更短，响应JSON≤1MiB，失败只返回安全错误。PullItem携带稳定idempotency_key、kind/title/url/source/section/text/images/published_at。建议业务采集≤12秒、最多20条、文字≤2000字符，避免插件侧调用模型或主动推送；Bot统一总结并沉淀见闻。

HTTP被动服务无需插件Scoped Token与模型Key。仅手动完整卡片推送需要Client.Push和出站Token；NAT pull兼容方式继续使用Runner.Run。

协议 v2.4 新增 `CapLLMDigest` 与 `Client.Digest(ctx, DigestRequest)`：

```go
out, err := client.Digest(ctx, external.DigestRequest{
    System: "按插件业务要求处理公开素材，返回 JSON 对象",
    User: publicMaterial, MaxTokens: 4096, JSONObject: true, Operation: "example",
})
// out.Text 为模型原文；业务解析、去重与卡片排版由插件完成。
```

需要管理员实授 `llm_digest`，调用 `POST /api/plugins/v1/digest`，客户端超时185秒。System最多16KiB、非空User最多128KiB；max_tokens默认4096、范围128–8192；json_object校验合法JSON对象；operation仅接受1–48字符 `[a-z0-9._-]` 标签。模型走宿主面板digest（缺省跟随summary），不读取个人聊天记忆/画像，不向插件暴露模型Key。主动卡片推送另需 `push_forward`，适用于全部运行时。

托管二进制与生成的Compose自动注入 `LUNARVOW_BASE_URL` / `LUNARVOW_PLUGIN_ID` / `LUNARVOW_PLUGIN_TOKEN`。实现HTTP动作时可在 `HandleCommand` 中调用Digest再Push；SDK动作上下文5分钟、响应期限310秒，覆盖服务器较短WriteTimeout。插件可继续用Runner.Run完成启动注册和心跳。

宿主定时配置 `{schedule_enabled,schedule_times,schedule_options:{action_id,payload?}}` 对所有运行时有效，默认动作run_now。HTTP动作直接调用，pull动作经心跳领取；payload合并宿主的trigger_kind=scheduled和北京时间slot。插件应以命令ID或slot做业务幂等，无需主仓增加业务代码。pull_read保留给自主上网公开素材拉取。
