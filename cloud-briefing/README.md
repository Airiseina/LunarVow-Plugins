# LunarVow 云端轻量简报 v2

完全独立的 Python 3.12 容器插件，支持 `pull` 和 `http` 控制模式，只通过 `/api/plugins/v1` HTTP 与 LunarVow 通信。不连接主程序数据库；无无头浏览器、无本地模型、无重型内容采集服务。依赖为 requests、python-dotenv、defusedxml。

## 三步接入（默认pull）

1. LunarVow「插件管理 → 接入新插件」选择 `pull`，插件ID填 `cloud-briefing`，保存生成的一次性 Scoped Token。
2. 复制本目录 `.env.example` 为 `.env`，填写 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID=cloud-briefing`、`LUNARVOW_PLUGIN_TOKEN`，以及远程 `LLM_BASE_URL`、`LLM_API_KEY`、`LLM_MODEL`。
3. 执行 `docker compose up -d --build`。自动注册后，在「配置与操作」直接编辑主题、信源、推送时间，点击「立即生成并推送」或「检测信源连通性」。pull动作在下一次30秒心跳领取，执行结果显示条数及 `run_id`。

同机Docker可用 `LUNARVOW_BASE_URL=http://host.docker.internal:18080`；同网络可填写Bot服务名。HTTPS、路径前缀、Query参数均保留，例如 `https://bot.example.com/lunar?tenant=demo`。远程模型接口可为 `http://gateway:3000/v1`、带Query的URL或完整 `/chat/completions` 路径。

## 面板动态配置

| 字段 | 默认 / 限制 |
| --- | --- |
| `schedule_times` | 北京时间 `["08:30"]`，1～3个严格 `HH:MM` |
| `topics` | `["AI 进展", "科技热点", "游戏资讯"]`；供搜索与LLM筛选分类 |
| `max_items` | 10，范围3～30；实际信源不足时可少于上限 |
| `sources` | RSS/热榜列表；每项包含名称、`rss`或`hot_json`、URL、主题提示、启用开关 |
| `fetch_article` | true；抓取有限前缀以提升摘要质量 |
| `llm_model` | 空字符串；覆盖环境变量模型名 |

pull注册与心跳下发的业务配置非法时，记录不含输入值的中文校验原因，保留上一份有效配置、同步启用开关，并继续核对回执和消费命令；`config_values: null` 或缺省不清空已有配置。HTTP `PUT /config` 的非法字段仍返回400及具体校验原因。命令回执遇400/404会确认跳过并处理后续条目；401/429/5xx或网络故障保留30秒重试。

初始提供OpenAI RSS与Hacker News RSS；可在面板替换为自己能访问的公开信源。配置校验后持久化并即时更新后续任务，时间变更立即重算下一时刻。任务执行时保持其配置快照；停用在推送前再次检查，停用期间仅保留控制循环。

## 信源、总结与去重

RSS 2.0与Atom 1.0使用防实体扩展的XML解析器；单源HTTP超时8秒，响应上限512 KiB。热榜JSON兼容嵌套 `data`、`items`、`results`，接受 `title`、`url/mobileUrl/link` 和 `hot/rank`。4线程并发、每源最多30条，总候选最多80条，按信源轮流分配；单源故障独立跳过。

`fetch_article=true` 时并发读取候选原文最多256 KiB前缀，剥离HTML脚本/样式，保留最多1200字符要点。去重后的候选按信源轮询顺序，仅取前 `min(36, max(24, max_items * 2))` 条参与正文抓取与模型总结；每条送入模型的正文最多800字符。整份evidence JSON（含标题、URL等元数据）最多28,000字符，预算不足时改用最多160字符摘录，仍不足则停止追加。远程OpenAI兼容LLM负责主题筛选、同事件归并及结构化中文标题/导语/详情；多来源链接从已知候选映射，丢弃模型自造链接。输出使用多个纯文本节点（`images: []`），同时提供精简 `fallback_text` 与纯文本 `summary_json`；不下载新闻配图以保持云端资源占用较低。推送前校验Body≤16 MiB、图数≤15、单图解码≤2 MiB及归档无内嵌图片。

可选网页搜索：设置 `SEARCH_API_URL`、`SEARCH_API_KEY`、`SEARCH_PROVIDER`。`brave` 使用 `X-Subscription-Token`，接口返回 `web.results`；`openserp` 使用 Bearer，接口需兼容GET参数 `q`、`count`、`freshness` 及 `data/items/results` 返回结构。可配置自建适配网关，不同OpenSERP产品的非兼容接口需先适配。最多搜索前6个主题；留空URL完全关闭搜索。搜索失败保留普通信源。

SQLite位于 `/app/data/cloud_briefing.sqlite3`，Compose持久化到 `cloud_briefing_data`。规范化URL剥离 `utm_*`、`spm`、`fbclid`、`gclid`、`ref`，标题统一Unicode/大小写/空白；受理成功仅登记待核对指纹，每次心跳和业务运行查 `/runs` 最近20条回执。只有目标 `state == "confirmed"` 才标记已送达，72小时后失效；部分、失败及未知送达不排除新闻。长时间离线造成回执移出20条窗口时，不会错误标记已推。

## HTTP直连模式

HTTP模式采用两步接入：

1. 设置 `PLUGIN_MODE=http`，填写插件ID和控制面 `PLUGIN_SERVER_BEARER_TOKEN`，先留空 `LUNARVOW_PLUGIN_TOKEN`，运行 `docker compose up -d --build`。此时8090控制面可响应 `/manifest`、`/config` 和信源检测；未配置出站Token时跳过注册、心跳、定时推送与回执补报，`run_now` 明确返回缺少Token。在LunarVow选择HTTP接入，填写插件控制面URL及控制面Token，让Bot完成 `/manifest` 探测。
2. 将LunarVow接入完成后返回的一次性Scoped Token写入 `.env` 的 `LUNARVOW_PLUGIN_TOKEN`，确认 `LUNARVOW_BASE_URL` 正确，再运行 `docker compose up -d` 重建服务，即启用注册、心跳和推送。

出站Scoped Token与入站控制面Token分别配置。pull模式仍必须完整配置出站地址、插件ID与Token，否则报错退出。

| 接口 | 请求 / 响应 |
| --- | --- |
| `GET /manifest` | 返回完整Manifest |
| `PUT /config` | `{enabled, config_version, config_values}`，校验并持久化，旧版本不回滚新配置 |
| `POST /actions/run_now` | `{command_id, payload:{}}`，立即返回200和「已受理后台生成并推送，请稍后在推送历史查看结果」，后台完成后查推送历史；停用、忙碌、缺少Token则直接返回failed |
| `POST /actions/test_sources` | 同步检测所有启用信源并逐项回报；4并发、单源至多8秒、总预算9秒，未完成的源标「超时」，确保10秒内返回 |

设置控制面Token后全部接口要求 `Authorization: Bearer <PLUGIN_SERVER_BEARER_TOKEN>`；留空则不校验。Compose默认只映射宿主机 `127.0.0.1:8090`。同Docker网络可通过插件服务的容器DNS名访问8090（为两个Compose配置同一外部网络）；Bot容器内的127.0.0.1并非宿主机。如服务名冲突，可给插件在共享网络设置 `cloud-briefing` 别名，控制面地址使用 `http://cloud-briefing:8090`。

两种模式共用执行锁、配置和命令ID防重。忙碌时立即回报「当前已有简报任务正在运行」。命令先登记再执行，完成先落SQLite；pull调用 `/commands/{id}/finish`，网络失败30秒后补报；HTTP `run_now` 返回后台受理结果，检测信源同步返回。HTTP命令在启动任务前持久化标记回报归属，即使线程立即完成、失败或容器重启，也不会再次进入pull回执队列。重发同一ID不会启动第二次任务，执行中返回已受理，完成后返回缓存结果。进程中途崩溃后原命令报告失败，请在面板发新命令重试。定时键为 `cloud-briefing:YYYY-MM-DD:HH:MM`，手动键包含微秒时间戳。启动等待未来时刻，迟到超过10分钟跳过，不补发停机期间任务。

## 构建、验证与运维

```sh
python -m pip install -r requirements.txt
python -B -m unittest discover -s tests -v
docker compose --env-file .env.example config -q
docker build -t lunarvow-cloud-briefing:local .
docker run --rm -v "${PWD}/tests:/app/tests:ro" lunarvow-cloud-briefing:local python -B -m unittest discover -s tests -v
docker compose logs -f briefing
```

单元测试均使用本地回环服务，覆盖RSS/Atom/热榜/搜索、正文前缀、模型、配置、命令、HTTP控制面、载荷约束和送达去重，不需要真实Token或外网。默认容器非root运行，内存上限384 MiB、CPU上限1核，适合与Bot共享4核4G服务器；超大信源仍受下载与候选预算限制。设置 `TZ=Asia/Shanghai`，调度代码固定北京时间。

`.env`与数据目录已加入 `.gitignore`，构建上下文排除所有 `.env*`。认证头、配置密钥、原始模型响应和网络异常不会写日志。修改环境变量后执行 `docker compose up -d`；保留卷即可保留配置和去重记录。SIGTERM会停止调度并等待在途任务，Compose给出3分钟停止宽限。真实LunarVow面板和QQ分发需配置自己的服务后联调。
