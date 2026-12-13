# 贡献指南

感谢你对 **Goairix CLI** 的关注与贡献！无论是反馈缺陷、完善文档、提出功能建议还是提交代码，都非常欢迎。

如果你使用 AI 编码助手（Claude Code、Cursor、Codex、Gemini CLI、Antigravity 等）参与本仓库维护，请同时阅读 [AGENTS.md](AGENTS.md) 中的仓库架构与红线约束。

## 开发环境要求

- **Go**：遵循 [go.mod](go.mod) 中声明的最低版本（当前为 `1.26.11`）。
- **Git**：Linux / macOS 使用系统 Git；Windows 使用 Git for Windows。
- **隔离上层 `go.work`**：始终优先使用 `Makefile` 目标（默认已设置 `GOWORK=off`），手动执行 Go 命令时请加上 `GOWORK=off GOTOOLCHAIN=auto`。

## 本地开发与验证

```sh
# 1. 克隆仓库
git clone https://github.com/goairix/cli.git
cd cli

# 2. 运行全量静态检查与竞态测试
make vet
make lint            # 自动按需安装对应版本 golangci-lint v2，要求 0 issues
make test-race       # 全量单元测试（带 -race）

# 3. 运行集成测试（如涉及 stack / skill / scaffold）
GOWORK=off GOTOOLCHAIN=auto go test -count=1 ./tests/stack/...

# 4. 验证跨平台编译（如改动了 internal/cli、internal/scaffold 或 internal/stack）
GOWORK=off GOTOOLCHAIN=auto GOOS=windows GOARCH=amd64 go build ./...
```

如果本地同级目录存在 `../app`，提交涉及模板或脚手架的改动前请运行：

```sh
make check-app-drift
```

## 变更与兼容性原则

- **命令单一真相源**：新增或修改命令与选项时，同步更新 `internal/cli/commands.go`、中英文帮助文案（`internal/cli/run.go` / `internal/cli/stack.go`）与补全测试（`internal/cli/completion_test.go`）。手写解析的布尔标志统一使用 `matchBoolFlag`。
- **JSON 契约保护**：所有 `--json` 输出遵循 [docs/compatibility.md](docs/compatibility.md) 中的只增不减原则；涉及 JSON 输出变更时须同步更新 `internal/cli/json_contract_test.go` 与文档。
- **模板与 `goairix/app` 对齐**：避免在 `internal/scaffold/templates/` 中与上游 `goairix/app` 产生未同步分叉。
- **跨平台安全**：注意 Windows NTFS 文件句柄锁与路径差异，避免依赖平台特定的外部 Shell 工具（如 GNU `tar`）。

## 提交与 Pull Request 规范

- **分支命名**：推荐使用 `feat/<简述>`、`fix/<简述>` 或 `docs/<简述>`。
- **提交信息**：遵循 [Conventional Commits](https://www.conventionalcommits.org/)（`feat(...)`、`fix(...)`、`docs:`、`test(...)`、`refactor(...)`、`ci(...)`、`chore(...)`）。
- **小步聚焦**：每个 PR 尽量聚焦一个明确目标，附带对应单元测试或回归测试，并如实勾选 PR 模板中的验证清单。

## 报告问题与安全漏洞

- **Bug 反馈与功能建议**：请使用对应 [Issue 模板](https://github.com/goairix/cli/issues/new/choose)，并尽量附上 `goairix version --json` 与 `goairix doctor --json` 输出。
- **安全漏洞**：请勿公开披露，按照 [SECURITY.md](SECURITY.md) 通过 GitHub Security Advisories 私密提交。

## 行为准则

本项目遵循 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)，请所有参与者在沟通协作中保持尊重与建设性态度。
