# File Browser HY 开发约定

## 项目与验证

- 本仓库是 `forthedreamhy/filebrowser`。日常开发和提交使用 `main`，跟踪 `origin/main`。仅在准备正式发布时创建 `release/vX.Y.Z-hy` 分支。
- Go 模块沿用 `github.com/filebrowser/filebrowser/v2`，Vue 前端位于 `frontend/`。
- 在目标版本上做小范围变更，遵循现有风格和 Conventional Commits。安全修复使用独立分支，按根因拆分提交，相关路径共用校验逻辑。
- 回归测试同时覆盖错误场景和正常操作。后端运行 `go test ./...` 和 `go vet ./...`。前端在 `frontend/` 使用 `package.json` 指定的 pnpm，执行 `pnpm install --frozen-lockfile`、`pnpm run test` 和 `pnpm run build`。发布构建先生成前端资源，再编译 Go 程序。

## 安全报告

1. 核对报告指向的仓库、版本和实际代码路径。查阅已发布公告、历史修复和相关版本，合并同一根因的重复报告。
2. 记录结论、文件与行号、受影响版本、权限及配置前提。区分已确认、已修复、不可达、不适用和重复。已修复的问题附修复提交。
3. 已确认的问题按实际前提评估 CVSS v3.1。公告用简短标题，正文说明影响、根因、复现条件、修复、缓解措施和参考链接。未公开的报告及敏感细节留在私有渠道。
4. 未修复的问题保留在 triage。修复通过验证后准备草稿，核对实际受影响范围和已包含修复的版本。修复版发布后再公开公告。关闭、对外回复或发布公告前确认维护者已授权。
