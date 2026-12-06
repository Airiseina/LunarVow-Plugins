# LunarVow 外部插件合集

本仓库收录面向 [LunarVow](https://github.com/Airiseina/LunarVow) 外部插件协议 v2（`/api/plugins/v1`）的独立外部插件。每个子目录均可单独复制、构建与部署，仅通过 HTTP 与主程序通信，运行状态保存在各自卷中，不直接访问主程序数据库。

## 插件目录

| 目录 | 说明 | 通信模式 | 推荐部署位置 |
| --- | --- | --- | --- |
| [`cloud-briefing`](cloud-briefing/README.md) | 轻量云端资讯简报：RSS/Atom、热榜 JSON、可选公开搜索与远程 LLM 摘要 | `pull` / `http` | 云端服务器或本地 |
| [`hot-briefing`](hot-briefing/README.md) | 多源热点图文简报：NewsNow / TrendRadar、RSS/Atom、可选 RSSHub X List、远程 LLM 总结与配图压缩 | `pull` | 本地电脑或独立节点 |

## 快速接入

1. 在 LunarVow 管理后台「插件管理 → 接入新插件」为目标插件创建配置，获取一次性 Scoped Token。
2. 进入对应插件目录，将 `.env.example` 复制为 `.env`，填写 `LUNARVOW_BASE_URL`、`LUNARVOW_PLUGIN_ID`、`LUNARVOW_PLUGIN_TOKEN` 及远程模型/信源配置。
3. 在对应插件目录执行：
   ```sh
   docker compose up -d --build
   ```

各插件使用独立的 Scoped Token、Compose 项目名与持久化卷，互不干扰。详细配置与测试命令请查看各插件目录内的 `README.md`。

## 安全与隐私说明

* 根目录与子目录 `.gitignore` 默认忽略 `.env`、运行期 `data/`、SQLite 数据库、缓存与预览输出；请勿提交包含真实密钥、Token 或个人隐私的配置与运行数据。
* `hot-briefing/docker-compose.yml` 仅通过镜像名引用第三方开源容器（NewsNow / RSSHub），仓库本身不包含第三方源码副本。

## 开源许可

本仓库自研代码采用 [MIT License](LICENSE) 开源。若后续合入第三方开源插件，将在对应子目录内完整保留其原始 `LICENSE`、版权声明及上游来源说明。
