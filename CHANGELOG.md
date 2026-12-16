# 变更记录

- 2026-12-16（daily-briefing 3.3.1）：恢复合并转发「`📋 概览` → 按板块分条目录（`【板块】\n#1 标题…`）→ 顺序编号详情卡（`#1 【板块】标题`）」排版格式，统一节点展示名与纯文本降级格式。

- 2026-12-15（daily-briefing 3.3.0）：迁移至协议 v2.4，默认通过宿主 `llm_digest` 使用面板模型，无需独立模型密钥；提示词、防素材注入、关注主题语义优先、最多80条候选的三并发分批编辑、全局同事件归并与2～4板块卡片排版全部由插件维护。保留显式独立 LLM 与离线 mock、图片压缩、真实来源回填、`push_forward` 与 `pull_read`。托管 HTTP 模式保留生成/核对/检测动作和图片配置，仅隐藏独立模型与自管定时字段；支持宿主通用定时 `run_now` 的 `trigger_kind` / `slot` 及确定性幂等键。修正宿主模型和 HTTP 长请求超时，按已确认送达时间进行24小时去重（旧版为72小时）。同步两插件 SDK vendor、刷新脚本与完整回归测试；release 产物哈希由发版 CI 按真实产物更新。

- 2026-12-07：配合主程序本次关注主题参数，`/pull` 显式 `keywords: []` 时不叠加面板主题；省略或传 null 时保持原有主题合并行为。

- 2026-12-07（3.2.0）：`/pull` 候选池上限提升至30条，合并请求关键词与面板关注主题，并在排序后按信源轮转，避免单个平台占满候选池；14秒预算内只对前16条抓正文与补图，其余保留原生摘要和封面。面板基础字段与六组平台按显式顺序排列，RSS、自定义信源、平台凭据和网络等配置分别分组。同步升级商店声明与运行时版本，无依赖或vendor变更。

- 2026-12-07（3.0.0）：合并为单一 `daily-briefing` 纯 Go 插件，删除旧双模块、共享模块与容器编排，保留用户本地 `hot-briefing/data/`。新增56个内置HTTP/RSS子源、六组多选芯片配置、原生封面/HTML补图、5秒单源/6并发/12秒pull预算、TTL单飞与两小时旧缓存降级、国内/海外代理分流、可选官方AI RSS/搜索及X零网络占位。保留SDK v2.2、NAT心跳、原子JSON、72h送达去重与离线mock；发布流程与索引改为仅daily-briefing 3.0.0。信源参考newsnext/newsnow（MIT），随包保留许可。

- 2026-12-07：清理旧 Python 依赖缓存 `.test-deps/`、本地临时构建目录 `dist/` 与 `cloud-briefing` 冗余 Docker 文件（`Dockerfile`/`docker-compose.yml`/`.dockerignore`），精简 `.gitignore` 重复项；同步重写根目录与 `cloud-briefing` / `hot-briefing` 文档，以插件商店一键安装为主线，明确 `hot-briefing/docker-compose.yml` 的伴生服务（`newsnow`/`rsshub`）定位。

- 2026-12-07：修复 Manifest 与商店声明版本不一致，统一默认 `briefing.Version=2.2.0` 并在发布构建注入声明版本；新增两插件 YAML 版本回归校验。外部商店源读取稳定 Release 产物，优先使用资产 digest，兼容 `.sha256` 校验文件，并保留外部下载地址。

- 2026-12-07（商店分发 2.2.0）：新增两份 `plugin.yaml`、纯 Go `cmd/gen-store-index`、初始 `plugins.json` 与 `plugins.list` 外部仓库声明约定。新增 `release-store.yml`：v* tag 自动测试、双 Linux 架构静态打包、生成 SHA-256/索引并上传 Release，正式 tag 将索引回写默认分支（`[skip ci]`）。商店订阅 `https://github.com/Airiseina/local-plugins/releases/latest/download/plugins.json`。hot 默认板块配置编译期嵌入，仅在隐式默认文件缺失时回退；原 CLI、HTTP 被动模式、权限和现有功能保持不变，共享代码同步到独立插件 vendor。

- 2026-12-06：hot-briefing 与 cloud-briefing clean-room Go 重写，接入 LunarVow SDK v2.1；增加独立目录 vendor、多阶段非 root 构建、原子 JSON 状态、送达核对及回环测试，移除 Python 运行依赖。旧 .env / data / SQLite 保留，不自动迁移。
