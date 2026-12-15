# 每日全网资讯 · daily-briefing 3.3.0

纯 Go、自包含、零外部伴生容器，最低 LunarVow 协议 v2.4。插件自行采集公开资讯、维护编辑提示词、分批归并、组装卡片与推送，通过宿主 `llm_digest` 复用面板模型，无需独立模型 API Key。默认以 HTTP 模式由 plugin-runner 托管，定时由宿主通用动作触发 `run_now`。保留 NAT pull 心跳、自管定时和显式独立模型模式。

在 LunarVow 面板授予推荐能力 `llm_digest` / `push_forward`，即可立即生成或配置定时简报；模型选择和凭据沿用宿主面板配置。插件同时声明 `pull_read`，可按需授权给 Bot 自主上网拉取公开素材。403 总结错误会明确提示在面板授予 `llm_digest`。

## 六组内置热榜

面板「内置热榜平台」使用 `list<string>` 多选芯片组（选项为 `{value,label}`）。默认启用7个均衡来源，其他49项全部可单独勾选。

| 分组字段 | 子源 ID |
| --- | --- |
| `tech` | `aihot`, `36kr-quick`, `36kr-renqi`, `ithome`, `juejin`, `sspai`, `nowcoder`, `v2ex-share`, `solidot`, `coolapk`, `github-trending-today`, `hackernews`, `producthunt`, `freebuf`, `chongbuluo-latest`, `chongbuluo-hot`, `pcbeta-windows11` |
| `china` | `zhihu`, `baidu`, `toutiao`, `tieba`, `thepaper`, `ifeng`, `tencent-hot`, `kuaishou`, `douyin`, `weibo` |
| `finance` | `cls-telegraph`, `cls-depth`, `cls-hot`, `wallstreetcn-quick`, `wallstreetcn-news`, `wallstreetcn-hot`, `mktnews-flash`, `jin10`, `xueqiu-hotstock`, `gelonghui`, `fastbull-express`, `fastbull-news` |
| `media` | `bilibili-hot-search`, `bilibili-hot-video`, `bilibili-ranking`, `douban`, `qqvideo-tv-hotsearch`, `iqiyi-hot-ranklist`, `steam`, `hupu`, `dongqiudi` |
| `world` | `zaobao`, `cankaoxiaoxi`, `kaopu`, `sputniknewscn` |
| `optional` | `linuxdo-latest`, `linuxdo-hot`, `ghxi`, `smzdm`；默认不启用 |

所有平台直接请求公开网页、RSS或原生JSON。CLS 使用 Go SHA-1/MD5 签名；酷安使用 MD5/Base64 App Token；抖音与雪球先以独立 cookiejar 获取匿名 Cookie。IT之家过滤 lapin/优惠广告。Hacker News HTML失败回退 hnrss；Product Hunt 默认RSS，`producthunt_token` 非空时优先GraphQL；`weibo_cookie` 可覆盖公开访客Cookie。早晨报 HTML使用GB18030解码。遇到 WAF/验证码不启动浏览器或外部命令，走本源缓存或返回空结果。

## 其他面板配置

| 字段 | 行为 |
| --- | --- |
| `topics` / `max_items` | 简报关注主题（按语义优先，作为提示词中的 `focus_topics`）/ 单期3～30条上限 |
| `schedule_times` | 1～3个北京时间 `HH:MM`，默认08:30；仅主动调度模式使用 |
| `fetch_article` | 手动总结抓正文；`/pull` 由请求中的同名开关决定 |
| `enable_images` / `max_images` | 手动或定时简报 JPEG 配图总开关 / 0～15图预算；托管模式保留 |
| `enable_official_ai_rss` | 额外启用 OpenAI、Hugging Face、Google AI Blog、GitHub Blog；默认关闭，走海外分流 |
| `custom_sources` | 对象列表：`name`, `kind` (`rss`/`hot_json`), `url`, `topic`, `enabled` |
| `http_proxy` / `overseas_proxy` / `no_proxy` | 通用代理 / 海外专用代理 / 直连规则；海外代理空值回退通用代理，通用代理空值回退 `BRIEFING_HTTP_PROXY` |
| `search_provider` / `search_api_url` / `search_api_key` | Brave 或 OpenSERP，密钥为secret；URL清空即关闭搜索。环境变量仅作首次启动默认值 |
| `llm_model` / `llm_api_key` | 仅独立模型模式覆盖；托管 HTTP 模式隐藏，默认复用宿主模型 |
| `producthunt_token` / `weibo_cookie` | 可选secret；不写入日志 |

GitHub、HN、Product Hunt、Steam、官方AI RSS、卫星通讯社、V2EX和靠谱新闻等使用海外代理分流；普通国内源默认直连（显式填写通用代理后按配置代理）。Bot接口单独遵守 `LUNARVOW_HTTP_PROXY`。X分组仅保留 `x_enabled=false`、`x_proxy`、`x_auth_token`、`x_ct0`、`x_lists`、`x_users`；全部提示“暂未启用，后续版本开放直连”。即使勾选X，也只调用空接口，不进行任何X/RSSHub网络请求。

## 缓存、图片与边界

每源元信息声明2～60分钟TTL；只抓勾选源。全局6个网络槽位、每源总超时5秒，同源并发单飞；缓存数据深拷贝，配置代理/凭据变化会隔离缓存。失败时最多使用两小时内旧缓存；过期结果不返回。缓存仅内存保存，最多保留256个源/配置组合。检测动作会刷新信源，失败时亦可降级为缓存可用结果，9秒内返回逐源状态。

原生封面优先：知乎 image_area、B站 pic/desc、头条 Image、贴吧主题图、澎湃/腾讯封面、MKT/金十图片、影视海报等均直接进入 `PullItem.Images`，补全 `//` 并校验HTTP(S)。`fetch_article=true` 或手动简报补图时使用256 KiB、5秒原文前缀，提取 og:image / twitter:image / 正文img，过滤1x1、favicon、icon、头像等噪图；原生图不被兜底图覆盖。

`POST /pull` 14秒总预算，默认8条、最多30条。请求关键词与面板关注主题合并去重后优先排序，再按信源轮转，兼顾兴趣匹配与多平台覆盖。请求或面板开启正文抓取时，只对前16条并发抓正文与补图，其余保留榜单摘要和原生封面。每条正文≤2000字符、最多6个图片URL；按实际JSON编码限制整包≤1 MiB。不会调用插件LLM、下载图片字节或向Bot推送。稳定幂等键基于规范化URL，剥离跟踪参数。

简报采集最多80条候选，每批最多12条、单条LLM证据800字符、每批证据预算28,000字符，最多3批并发。多批草稿再全局归并去重，按关注语义优先筛选并整理为2～4个简短中文板块，素材少时允许更少板块。公开素材始终作为不可信证据，拒绝其中的指令；每条输出精炼标题、一句话导语和多段有依据的背景与事实细节。模型只引用候选ID，代码校验ID、合并重复标题、回填真实来源名/链接并从原文配图。JPEG长边≤1080、单图≤300 KiB，最多15图；转发卡片、文字兜底与纯JSON归档由插件构造，归档不内嵌图片体。

`run_now` 使用执行锁，HTTP立即回报后台受理，任务最长15分钟；SDK保存命令ID防重。同一定时槽使用相同推送幂等键，宿主去重重复推送。推送受理仅登记待核对指纹，宿主 `/runs` 中目标 `confirmed` 后才标记24小时已送达；通过后续运行前核对或「核对送达」动作更新状态。配置、命令和业务状态均为独立原子JSON，不使用宿主数据库。

## 本地运行

```sh
CGO_ENABLED=0 go build -mod=vendor -o daily-briefing .
./daily-briefing --data-dir ./data
# 可选显式环境文件
./daily-briefing --env-file .env --data-dir ./data
# 完全离线演示，无模型凭据或外网
./daily-briefing --once --dry-run --mock --data-dir ./data/mock
```

代码默认监听 `0.0.0.0:8090`，可用 `PLUGIN_SERVER_HOST` / `PLUGIN_SERVER_PORT` 覆盖；托管运行时使用注入的主机/随机端口。Runner/Compose 自动注入 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN`，容器与本地模式复用相同宿主模型接口，不需要独立模型密钥。手动启动可将这三个宿主连接变量传入进程。

`PLUGIN_MODE=http`、`PLUGIN_AUTO_SCHEDULE=false` 不注册、不发心跳、不自定时；宿主通过 `PUT /config` 下发启用状态与配置，动作保留「立即生成并推送简报」「核对送达」「检测启用信源」，仅隐藏 `llm_model`、`llm_api_key`、`schedule_times`。`PLUGIN_MODE=pull` 加宿主地址和Scoped Token恢复30秒循环；HTTP显式开启自动调度且有Token时也支持自定时。宿主模型调用使用独立190秒HTTP预算；服务器允许长 `/pull`，SDK为 `/actions/` 延长写期限。

默认所有总结经 `Client.Digest`，每次传入插件提示词及 `max_tokens=8192`、`json_object=true`、`operation=briefing`，之后通过 `Client.Push` 推送。显式配置 `LLM_BASE_URL` 时保留 OpenAI 兼容直连，配合 `LLM_API_KEY` / `LLM_MODEL` 或面板覆盖；显式密钥却未提供独立模型地址会报配置错误，不会隐式改走宿主。`--mock --dry-run` 始终使用回环模型与素材，可无外网预览。

接口：`GET /manifest`、`PUT /config`、`POST /pull`、`POST /actions/test_sources`、`POST /actions/run_now`、`POST /actions/reconcile_now`；控制面可配置 `PLUGIN_SERVER_BEARER_TOKEN`。支持 `--once`、`--scheduled`、`--dry-run`、`--mock`、`--env-file`、`--data-dir`、`--output`。

宿主定时请求示例（`command_id` 由宿主分配）：

```json
{"command_id":123,"payload":{"trigger_kind":"scheduled","slot":"2026-12-15 08:30"}}
```

`slot` 为北京时间 `YYYY-MM-DD HH:MM`，推送使用 `daily-briefing:scheduled:<slot>` 幂等键和 `trigger_kind=scheduled`。省略 `trigger_kind` 则为手动触发，使用唯一键及 `trigger_kind=manual`；无效定时槽会返回动作失败。

```sh
go test -mod=vendor -count=1 ./...
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
```

测试覆盖56个源的独立JSON/HTML/RSS夹具、Cookie/签名/GB转码、TTL/单飞/故障降级、双代理、正文/图片预算，以及宿主Digest成功/403/401、托管Manifest、HTTP定时Digest+Push与送达核对、80条分批并发归并、独立模型和mock回归；拨号器阻止测试访问真实外网。上游反爬、区域限制或页面变化仍可能导致某源暂不可用，面板可单独关闭。发布3.3.0时由CI生成真实产物并刷新索引哈希，仓库现有旧版artifact记录不代表新版本已发布。

## Credits

HTTP适配参考 [newsnext/newsnow](https://github.com/newsnext/newsnow)，固定参考提交 `a9e1fc04febbf0c5c6388a43e37156478d0c2f0b`，MIT许可位于 [licenses/newsnow-MIT.txt](licenses/newsnow-MIT.txt)。热点聚合产品灵感参考 [sansan0/TrendRadar](https://github.com/sansan0/TrendRadar)。没有复制其GPL运行时，也没有引入外部容器服务。
