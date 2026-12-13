# Goairix CLI 开发指南（仓库维护者 & AI Agent）

本文件面向维护 `github.com/goairix/cli` 仓库本身的开发者与 AI Agent，说明架构分层、构建约束、契约红线与跨平台验证标准。

## 工具链与日常命令

- **最低 Go 版本**：遵循本仓库 `go.mod`（当前为 `go 1.26.11`）。
- **必须关闭上层工作区污染**：上层目录可能存在 `../go.work`，运行 Go 命令时优先使用 `make` 目标（内置 `GOWORK=off` 与工具链自动解析），手动执行时始终加 `GOWORK=off GOTOOLCHAIN=auto`。
- **常用校验命令**：
  ```bash
  make test             # 单元测试（./internal/... ./cmd/...）
  make test-race        # 带竞态检测的全量单测
  make vet              # go vet ./...
  make lint             # golangci-lint v2（要求 0 issues）
  make check-app-drift  # 校验内嵌模板与本地 ../app 仓库零漂移
  GOWORK=off GOTOOLCHAIN=auto go test -count=1 ./tests/stack/...  # 集成测试
  ```

## 目录架构

| 目录 | 职责 |
| --- | --- |
| `cmd/goairix/` | CLI 入口（委托 `internal/cli.Main()`） |
| `cmd/templatepack/` | 生成带 SHA-256 校验的 `goairix-templates.zip` 发布资产 |
| `cmd/appsync/` | 检测与同步 `internal/scaffold/templates/` 与 `../app` 模板漂移 |
| `internal/cli/` | 命令路由、参数解析（`commands.go` 单一真相源）、中英双语帮助、Shell 补全、`context` 聚合快照与 JSON 契约测试 |
| `internal/scaffold/` | 项目创建、组件追加（`add`）、三方模板升级（`upgrade`）、模块生成（`module add`）、历史包下载校验与工作区 `go.work` 临时隔离 |
| `internal/stack/` | `schemaVersion: 2` 本地多微服务工作区编排、端口/配置合成、本地/外部中间件、托管网关、热重载、全屏 TUI（`dash`）、`go.work` 联调与 Proto 版本闭环 |
| `internal/check/` | `doctor` 工具链探测、DDD 导入边界 AST 检查、服务与工作区规范巡检 |
| `internal/locale/` | 中英文双语文案与错误本地化 |
| `skills/goairix-cli/` | 内嵌到业务服务与工作区的 AI Agent 技能文档（由 `skills/embed.go` 打包） |
| `tests/stack/` | 端到端黑盒集成测试（含对 `skills/goairix-cli/SKILL.md` 示例命令的可执行校验） |

## 关键不变量与红线（强制）

1. **命令定义单一真相源（[internal/cli/commands.go](internal/cli/commands.go)）**：
   - 新增或修改任何子命令/参数，必须同步更新 `commandSpecs`、中英文 help 文本（`run.go` / `stack.go`），并通过 `TestHelpCoversAllCommandSpecs` 与补全测试。
   - 手写解析的布尔参数必须统一使用 `matchBoolFlag`（同时支持 `--flag`、`--flag=true`、`--flag=false` 及中英文错误提示）。
2. **机器可读 JSON 契约锁（[internal/cli/json_contract_test.go](internal/cli/json_contract_test.go) & [docs/compatibility.md](docs/compatibility.md)）**：
   - 所有 `--json` 输出字段仅允许向后兼容地追加，禁止破坏既有字段名与类型；新增 JSON 命令或字段必须同步更新 `json_contract_test.go` 与 `docs/compatibility.md`。
3. **模板与 `../app` 零漂移**：
   - 严禁单独魔改 `internal/scaffold/templates/` 导致与 `../app` 分叉；涉及模板变动后必须跑 `make check-app-drift` 确认零漂移。
4. **工作区 `go.work` 零 `replace` 原则**：
   - `stack link` 与 `scaffold.ApplyAdd` 绝不允许把跨仓库相对路径 `replace` 持久化写入业务服务的 `go.mod`；候选目录校验阶段注入的临时 `replace` 必须在提交前清除干净。
5. **Windows 跨平台红线**：
   - 进程终止使用 `taskkill /PID /T /F` 并轮询确认退出，二进制替换与 `pids.json` 写入必须保留 NTFS 重命名重试与进程内锁。
   - 禁止依赖外部 `tar` 解压 `.tar.gz`（Windows Git Bash 的 GNU `tar` 会把盘符 `C:` 误判为远程主机），归档解压统一使用 Go 标准库 + `os.OpenRoot`。
   - macOS 打包跨平台源码/模板归档时避免产生 `._*` AppleDouble 文件（使用 `git archive` 或 `COPYFILE_DISABLE=1 tar`）。
   - 任何改动涉及 `internal/stack`、`internal/scaffold` 或 `internal/cli` 时，至少通过 `GOOS=windows GOARCH=amd64 go build ./...` 验证交叉编译。
6. **技能文档可测性**：
   - 修改 `skills/goairix-cli/SKILL.md` 时，保留 `tests/stack/skill_test.go` 校验的 `catalog` 预览命令与 `make test` 示例，并跑 `go test ./tests/stack/...` 验证。

## 提交与发布规范

- 使用 Conventional Commits（`feat(...)`、`fix(...)`、`ci(...)`、`docs:`、`chore(release):`）。
- 发版时同步更新 `internal/scaffold/project.go`（`Version`）、`internal/scaffold/templates/manifest.json`（`version`）与 `CHANGELOG.md`，运行 `make vet && make lint && make check-app-drift && make test` 及 `go run ./cmd/templatepack -tag <vX.Y.Z>` 校验一致后再打附注标签。
