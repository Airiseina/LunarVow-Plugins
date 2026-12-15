# 构建依赖与许可证

本目录是唯一插件 Go 模块 `github.com/Airiseina/local-plugins/daily-briefing`。内部协议/总结/状态引擎位于 `internal/briefing`，原生信源位于 `sources`；不再引用仓库外的共享 briefing 模块。

完整 vendor 支持离线 `CGO_ENABLED=0 go build -mod=vendor .`，不解析外部 replace 路径。插件运行时不需要 Go 编译器、Node.js、Python、curl、浏览器、数据库或伴生服务。Go标准库处理HTTP、Cookie、XML、JSON与签名；已有 `golang.org/x/net/html` / `httpproxy` 处理HTML和代理，`golang.org/x/text/encoding/simplifiedchinese` 处理GB18030，`golang.org/x/image/draw` 负责纯Go图片缩放，yaml.v3用于保留的配置解析和商店版本测试。

LunarVow 协议 v2.4 SDK 为纯标准库，通过已固定的vendor快照构建，包含 `Client.Digest` 和延长 `/actions/` 写期限的 HTTP Runner。`go.mod` 与 `vendor/modules.txt` 中 `../../LunarVow/sdk/external` replace仅用于开发时刷新SDK；可从根目录运行 `./scripts/vendor.ps1 -SdkPath <sdk/external路径>`，默认同步 daily-briefing、fish-chicken 和 cmd/gen-store-index，亦可用 `-Modules daily-briefing,fish-chicken` 限定范围。脚本临时使用指定 SDK 路径，结束时恢复相对 replace；`-FishChickenSdkPath` 仍可单独覆盖 fish-chicken。`vendor.sha256` 为全部vendored文件提供小写SHA-256清单。

Go依赖自身许可证保留在vendor；HTTP端点/解析规则参考的 NewsNow MIT许可额外保存在 `licenses/newsnow-MIT.txt`，来源提交 `a9e1fc04febbf0c5c6388a43e37156478d0c2f0b`。GitHub发布包同时包含本项目MIT许可、该目录许可和第三方依赖许可。版本变量为 `github.com/Airiseina/local-plugins/daily-briefing/internal/briefing.Version`，发布工作流从plugin.yaml读取版本注入，并以单测检查默认Manifest版本一致。
