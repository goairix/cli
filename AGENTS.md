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
| `internal/stackweb/` | 内置单二进制本地 Web 管理控制台（`stack web`，HTTP/SSE 后端与 `//go:embed` 前端静态资源） |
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
- **发版前强制门禁（验证 GitHub CI & Release Workflow 可通过）**：
  每次打版本 tag（`vX.Y.Z`）前，**必须逐项核对 `.github/workflows/release.yml`、`.github/workflows/ci.yml` 与 `.github/workflows/windows.yml` 的全部检查项**，确认全部通过后才能打标推送：
  1. **版本元数据一致**：同步更新 `internal/scaffold/project.go`（`Version`）、`internal/scaffold/templates/manifest.json`（`version`）与 `CHANGELOG.md`。
  2. **静态检查与模板零漂移**：
     ```bash
     make vet && make lint && make check-app-drift && make check-baseline
     ```
  3. **纯净 CI 环境单测与工作区集成测试**（屏蔽本机 Git 配置，模拟 GitHub Runner）：
     ```bash
     GOWORK=off GOTOOLCHAIN=auto GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
       go test -race -count=1 ./internal/... ./cmd/... ./tests/stack/...
     ```
  4. **`tests/integration` 门禁（`release.yml` 会执行 `go test ./...`，`ci.yml` 会执行 `integration-smoke`）**：
     - 只要修改了交互提问文案、CLI 子命令或 Shell 补全，**必须**同步检查并更新 `tests/integration/testdata/terminal.py` 与 `tests/integration/testdata/completion.py`；
     - 必跑 PTY 终端与补全集成测试，并编译检查全部 `./tests/integration`（若涉及 `module add` / `add` / `upgrade` / 模板变更，须同时实跑对应集成测试）：
       ```bash
       GOWORK=off GOTOOLCHAIN=auto GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
         go test -count=1 ./tests/integration -run '^(TestInteractiveTerminal|TestShellTabCompletion)$'
       GOWORK=off GOTOOLCHAIN=auto go test -c -o /dev/null ./tests/integration
       ```
  5. **跨平台构建、模板包与 Release 脚本预检**（打附注 tag 后、推送前）：
     ```bash
     GOWORK=off GOTOOLCHAIN=auto GOOS=windows GOARCH=amd64 go build ./...
     GOWORK=off GOTOOLCHAIN=auto go run ./cmd/templatepack -tag <vX.Y.Z> -o /tmp/goairix-templates-check.zip && rm -f /tmp/goairix-templates-check.zip
     TAG=<vX.Y.Z> DRY_RUN=1 bash .github/scripts/release.sh resolve
     ```
  6. **推送顺序与不可变标签原则**：高风险或大改动建议先 `git push origin main` 确认 GitHub `CI`（含 `integration-smoke`）与 `Windows x64` 全绿后再推送 tag；严禁强行修改/覆盖已推送且被 `proxy.golang.org` 缓存的正式版 tag（发版失败一律以新补丁号重新发布）。
