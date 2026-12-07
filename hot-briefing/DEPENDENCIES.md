# 构建依赖

两个运行入口都使用 `github.com/Airiseina/local-plugins/briefing` 共享引擎与 `github.com/Airiseina/LunarVow/sdk/external v0.1.0`。SDK 的 `sdk/external/v0.1.0` 尚未发布；此处版本号是待发布版本，默认构建使用本目录完整 vendor 快照，**不访问网络，也不解析容器外的 replace 路径**。

Go 1.26 自动采用 vendor：`go build -mod=vendor .`、`go test -race -count=1 ./...`、`go vet ./...`。Docker 构建上下文仅为本目录。可将本目录单独复制到任意位置构建。

`go.mod` 的 replace 只用于在完整仓库内刷新 vendor：共享引擎在 `../briefing`，SDK 在兄弟仓库 `../../LunarVow/sdk/external`。修改共享引擎或 SDK 后，从完整仓库执行 `scripts/vendor.ps1`。第三方版本和许可证保存在 vendor；`vendor.sha256` 记录所有 vendored 文件的 SHA-256，可审计 SDK 快照内容。

发布 SDK 时先在 LunarVow 打 tag `sdk/external/v0.1.0` 并推送，再移除对应 replace、执行 `go get github.com/Airiseina/LunarVow/sdk/external@v0.1.0` 并刷新 vendor。共享引擎随本仓库发布，当前以本地 replace + vendor 固定，不要求独立发布远程模块。

图片缩放使用纯 Go `golang.org/x/image v0.25.0` 的 `draw.BiLinear`，其 BSD 许可证保留于 `vendor/golang.org/x/image/LICENSE`；不引入 CGO。
