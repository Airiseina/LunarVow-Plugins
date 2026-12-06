# LunarVow 外部热点简报 v2（pull）

独立 Python 进程/容器，只通过 HTTP 调用 LunarVow 外部插件协议 v2 `/api/plugins/v1`。保留 NewsNow / TrendRadar 热榜、RSS/Atom、可选 RSSHub X List、两段式远程 LLM 总结及 JPEG 配图。全部状态位于本插件的 SQLite，不连接主程序 PostgreSQL。

## 三步接入

1. 在 LunarVow「插件管理 → 接入新插件」选择 `pull`，插件 ID 填 `hot-briefing`，保存生成的一次性 Scoped Token。
2. 在本目录复制 `.env.example` 为 `.env`，填入 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN`，并配置远程 `LLM_BASE_URL`、`LLM_API_KEY`、`LLM_MODEL`。
3. 在本目录执行 `docker compose up -d --build`。自动注册后，在「配置与操作」修改主题、时间及图片开关，点击「立即抓取并推送」。pull 动作在下一次心跳（约30秒内）领取，完成后显示条数和 `run_id`；受理与实际送达分开核对。

`LUNARVOW_BASE_URL` 支持内网 HTTP，例如 `http://host.docker.internal:18080`，也支持 HTTPS、路径前缀和 Query 参数，例如 `https://bot.example.com/lunar?tenant=demo`。插件只使用 Bearer Scoped Token。推送目标在 LunarVow 面板配置。

## 面板配置与本地信源池

| 字段 | 行为 |
| --- | --- |
| `schedule_times` | 1～3个北京时间 `HH:MM`，初始默认 `08:30`、`21:15`；环境变量 `BRIEFING_SCHEDULE` 可设置首次默认值 |
| `topics` | 板块名称、关键词、每板块1～10条、启用开关；空列表回退 YAML 板块 |
| `enable_images` / `max_images` | 图片总开关和0～15张预算 |
| `enable_x_sources` | 是否使用配置在本地信源池中的 X List |
| `extra_rss_urls` | 动态追加 RSS/Atom，不修改只读 YAML |

`config/sections.yaml` 是底层信源池。已有同名板块沿用该板块的信源；面板新建的板块使用全部本地信源池；额外RSS会追加到每个启用板块。面板列表非空时以其顺序、关键词、条数与启用状态覆盖本地板块规则。普通关键词任意命中，`+词`全部必含，`!词`命中即排除，英文或中文逗号分隔。例如 `模型,开源,+AI,!广告`。修改面板配置无需重启或改 YAML；任务使用启动时的配置快照，后续任务立即使用新配置。

本地 YAML 可配置 `newsnow` / `trendradar_hot` 的 `platform` 和 RSS 的 `url`、`first_party`、`max_age_hours`。信源独立故障隔离；RSS默认只采集72小时内有明确日期的文章。采集预算默认80候选、每源20条，按板块轮流分配以避免后面板块失去输入。

## 控制循环与去重

注册提交完整 `config_schema` 和 `actions`；每30秒心跳同步 `enabled`、配置版本和待执行命令。停用时仍发心跳，跳过定时任务与推送。配置保存在 `data/briefing.sqlite3`（卷 `briefing_data`），重启后在首次心跳前恢复。命令执行使用互斥锁；忙碌时返回「当前已有简报任务正在运行」。

面板下发的业务配置非法时，心跳记录不含输入值的具体校验原因，保留上一份有效配置并同步启用开关，仍继续处理本次回执核对与待执行命令。`config_values: null` 或缺省不清空已有有效配置。`/finish` 遇400/404时确认跳过该条并继续后续回执，网络故障、401/429/5xx仍按30秒节奏补报。

`run_now` 完成完整采集、总结、推送；`reconcile_now` 主动核对送达回执。命令ID先持久化，再执行；结果先写SQLite，再调用 `/commands/{id}/finish`，失败后按30秒节奏补报。同一命令不会重复执行。若进程在任务中崩溃，重启后该命令报告失败，请在面板创建新命令重试。

定时幂等键为 `hot-briefing:YYYY-MM-DD:HH:MM`，同日早晚推送相互独立；手动键为 `hot-briefing:manual:<精确到微秒的时间戳>`。启动只等待未来时刻；休眠超过10分钟的错过任务跳过。

推送受理后只登记待核对指纹；每次心跳及业务运行通过 `/runs` 最近20条回执核对。只有某个目标 `delivery_report.state == "confirmed"` 才进入72小时已送达指纹表；`partial`、未知或失败均不标记已推。URL剥离 `utm_*`、`spm`、`fbclid`、`gclid`、`ref`，标题按Unicode与空白归一化。若长时间离线使回执移出最近20条窗口，未核对的条目仍视为可推送。

## 总结、图片与离线预览

流程为采集 → 去重 → 远程LLM事件归并/选题 → 抓选中条目正文 → 分板块远程LLM中文事实总结 → 图片压缩 → 图文推送。输出包含标题、导语、详情、多来源链接；模型只能引用输入候选，优先保留原始官方来源。原文和图片失败保留其他文字。全期最多15图、每条最多2图；JPEG长边≤1080px、单图≤300 KiB，GIF取首帧、透明图铺白底。发送前校验16 MiB Body、15张图、单图解码≤2 MiB，`summary_json` 禁止内嵌图片。

原生 Python 3.12+：

```sh
python -m pip install -r requirements.txt
python -B -m lunarvow_briefing --once --dry-run --mock
python -m lunarvow_briefing --once --dry-run
python -m lunarvow_briefing --once
python -m lunarvow_briefing --once --scheduled
python -m lunarvow_briefing
```

`--dry-run` 不访问 LunarVow，也不标记已送达；普通dry-run仍抓真实信源并调用模型。`--mock` 使用纯回环 RSS、热榜、正文、LLM、图片服务，故意模拟 X 429，无需密钥或外网。JSON/Markdown/JPEG默认位于 `data/previews/`；支持 `--config`、`--env-file`、`--data-dir`、`--output`。

Compose 保留独立 `newsnow` 服务；需要 X 时运行 `docker compose --profile x up -d --build` 启动 RSSHub。把 X List ID 写入 `X_AI_LIST_ID`、`X_PRODUCT_LIST_ID`、`X_GAME_LIST_ID`，RSSHub凭据使用 `TWITTER_AUTH_TOKEN`。未填写ID自动跳过该源。每个List滚动24小时最多抓两次，失败也计入；RSSHub缓存12小时，无浏览器、无Redis。代理分别使用 `BRIEFING_HTTP_PROXY`、`LUNARVOW_HTTP_PROXY`、`RSSHUB_PROXY_URI`。

## 验证与运维

```sh
python -B -m unittest discover -s tests -v
python -B -m lunarvow_briefing --once --dry-run --mock
docker compose --env-file .env.example --profile x config -q
docker compose logs -f briefing
```

`.env`、SQLite和预览均已忽略，`.dockerignore` 防止密钥进入构建上下文。保留数据卷可保留配置、命令防重、X额度和已送达指纹；修改环境变量后 `docker compose up -d`。日志不输出认证信息或原始异常。真实模型、上游账号和QQ送达需使用自己的服务验证。
