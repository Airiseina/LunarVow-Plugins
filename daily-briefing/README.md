# 每日全网资讯 · daily-briefing 3.2.0

纯 Go、自包含、零外部伴生容器。默认以 HTTP 被动模式由 LunarVow plugin-runner 托管；Bot 负责自主上网调度与模型总结。插件亦支持 NAT pull 心跳模式和手动图文简报。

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
| `topics` / `max_items` | 手动总结关注主题 / 单期3～30条上限 |
| `schedule_times` | 1～3个北京时间 `HH:MM`，默认08:30；仅主动调度模式使用 |
| `fetch_article` | 手动总结抓正文；`/pull` 由请求中的同名开关决定 |
| `enable_images` / `max_images` | 手动简报 JPEG 配图总开关 / 0～15图预算 |
| `enable_official_ai_rss` | 额外启用 OpenAI、Hugging Face、Google AI Blog、GitHub Blog；默认关闭，走海外分流 |
| `custom_sources` | 对象列表：`name`, `kind` (`rss`/`hot_json`), `url`, `topic`, `enabled` |
| `http_proxy` / `overseas_proxy` / `no_proxy` | 通用代理 / 海外专用代理 / 直连规则；海外代理空值回退通用代理，通用代理空值回退 `BRIEFING_HTTP_PROXY` |
| `search_provider` / `search_api_url` / `search_api_key` | Brave 或 OpenSERP，密钥为secret；URL清空即关闭搜索。环境变量仅作首次启动默认值 |
| `llm_model` / `llm_api_key` | 手动总结覆盖；留空回退环境变量模型名/密钥 |
| `producthunt_token` / `weibo_cookie` | 可选secret；不写入日志 |

GitHub、HN、Product Hunt、Steam、官方AI RSS、卫星通讯社、V2EX和靠谱新闻等使用海外代理分流；普通国内源默认直连（显式填写通用代理后按配置代理）。Bot接口单独遵守 `LUNARVOW_HTTP_PROXY`。X分组仅保留 `x_enabled=false`、`x_proxy`、`x_auth_token`、`x_ct0`、`x_lists`、`x_users`；全部提示“暂未启用，后续版本开放直连”。即使勾选X，也只调用空接口，不进行任何X/RSSHub网络请求。

## 缓存、图片与边界

每源元信息声明2～60分钟TTL；只抓勾选源。全局6个网络槽位、每源总超时5秒，同源并发单飞；缓存数据深拷贝，配置代理/凭据变化会隔离缓存。失败时最多使用两小时内旧缓存；过期结果不返回。缓存仅内存保存，最多保留256个源/配置组合。检测动作会刷新信源，失败时亦可降级为缓存可用结果，9秒内返回逐源状态。

原生封面优先：知乎 image_area、B站 pic/desc、头条 Image、贴吧主题图、澎湃/腾讯封面、MKT/金十图片、影视海报等均直接进入 `PullItem.Images`，补全 `//` 并校验HTTP(S)。`fetch_article=true` 或手动简报补图时使用256 KiB、5秒原文前缀，提取 og:image / twitter:image / 正文img，过滤1x1、favicon、icon、头像等噪图；原生图不被兜底图覆盖。

`POST /pull` 14秒总预算，默认8条、最多30条。请求关键词与面板关注主题合并去重后优先排序，再按信源轮转，兼顾兴趣匹配与多平台覆盖。请求或面板开启正文抓取时，只对前16条并发抓正文与补图，其余保留榜单摘要和原生封面。每条正文≤2000字符、最多6个图片URL；按实际JSON编码限制整包≤1 MiB。不会调用插件LLM、下载图片字节或向Bot推送。稳定幂等键基于规范化URL，剥离跟踪参数。

手动简报最多36条候选、单条LLM证据800字符、证据总预算28,000字符。模型只引用已知候选URL；JPEG长边≤1080、单图≤300 KiB，最多15图，归档不内嵌图片体。`run_now` 使用执行锁，HTTP立即回报后台受理；SDK保存命令ID防重。推送受理仅登记待核对指纹，Bot `/runs` 中目标 `confirmed` 后才标记72小时已送达。配置、命令和业务状态均为独立原子JSON，不使用Bot数据库。

## 本地运行

```sh
CGO_ENABLED=0 go build -mod=vendor -o daily-briefing .
./daily-briefing --data-dir ./data
# 可选显式环境文件
./daily-briefing --env-file .env --data-dir ./data
# 完全离线演示，无模型凭据或外网
./daily-briefing --once --dry-run --mock --data-dir ./data/mock
```

代码默认监听 `0.0.0.0:8090`，本地示例 `.env` 设置为 `127.0.0.1:8090`；托管运行时使用其注入的主机/随机端口。`PLUGIN_MODE=http`、`PLUGIN_AUTO_SCHEDULE=false` 不注册、不发心跳、不自定时；`PLUGIN_MODE=pull` 加Bot地址和Scoped Token恢复原30秒循环。HTTP显式开启自动调度且有Token时也支持自定时。手动推送需要 `LLM_BASE_URL`、`LLM_API_KEY`、`LLM_MODEL`、`LUNARVOW_PLUGIN_TOKEN` 和独立 `push_forward` 授权。

接口：`GET /manifest`、`PUT /config`、`POST /pull`、`POST /actions/test_sources`、`POST /actions/run_now`、`POST /actions/reconcile_now`；控制面可配置 `PLUGIN_SERVER_BEARER_TOKEN`。支持 `--once`、`--scheduled`、`--dry-run`、`--mock`、`--env-file`、`--data-dir`、`--output`。

```sh
go test -mod=vendor -count=1 ./...
go test -mod=vendor -race -count=1 ./...
go vet -mod=vendor ./...
```

测试覆盖56个源的独立JSON/HTML/RSS夹具、Cookie/签名/GB转码、TTL/单飞/故障降级、双代理、正文/图片预算和协议回归；拨号器阻止测试访问真实外网。上游反爬、区域限制或页面变化仍可能导致某源暂不可用，面板可单独关闭。

## Credits

HTTP适配参考 [newsnext/newsnow](https://github.com/newsnext/newsnow)，固定参考提交 `a9e1fc04febbf0c5c6388a43e37156478d0c2f0b`，MIT许可位于 [licenses/newsnow-MIT.txt](licenses/newsnow-MIT.txt)。热点聚合产品灵感参考 [sansan0/TrendRadar](https://github.com/sansan0/TrendRadar)。没有复制其GPL运行时，也没有引入外部容器服务。
