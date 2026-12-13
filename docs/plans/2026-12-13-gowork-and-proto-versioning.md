# Goairix CLI 工作区 `go.work` 联调与 Proto 契约版本管理方案

- 日期：2026-12-13
- 范围：`github.com/goairix/cli`（`internal/stack`、`internal/scaffold`、`internal/check`、`internal/cli`）

## 1. 背景与问题

1. **服务 `go.mod` 绝对不能包含指向工作区相对路径的 `replace`**（例如 `replace github.com/goairix/agent/passport/api => ../passport/api`）：
   - 每个服务是独立 Git 仓库，一旦提交该 `replace`，CI / Docker 独立构建会立即失败。
   - 原本 `goairix stack link` 写入了相对路径 `replace`，且 `stack up / restart / test / env / ide` 硬编码了 `GOWORK=off`，导致无法使用 Go 官方的多模块本地开发机制 `go.work`。
2. **Proto `api/` 子模块契约缺少版本管理闭环**：
   - Go 多模块子目录标准版本标签为 `api/vX.Y.Z`（如 `api/v0.1.0`）。
   - 目前缺少查看契约状态、执行 `buf lint` + `buf breaking` 检查并打 `api/vX.Y.Z` 标签、以及在工作区一键同步调用方 `go.mod` 版本的 CLI 命令。

## 2. 总体架构

### 2.1 工作区 `go.work` 替代服务内 `replace`

- **自动维护 `<workspace>/go.work`**：
  - `stack init` 将 `go.work` 与 `go.work.sum` 加入工作区 `.gitignore`。
  - `SyncWorkspaceGoWork(root)` 扫描工作区内已检出的服务目录（及其 `api/` 子模块目录），自动生成/更新 `<workspace>/go.work`：
    ```go
    go 1.26.11

    use (
        ./chat
        ./passport
        ./passport/api
    )
    ```
  - 触发时机：`stack service new/add/remove`、`stack sync`、`stack link` / `--unlink`、`stack up`（若存在服务且有跨服务或本地多模块时）、`stack work sync`（或随 `stack sync` 自动刷新）。
- **精确控制 `GOWORK` 环境变量**：
  - 新增 `resolveStackGoWork(root string) string`：
    - 若 `<root>/go.work` 存在，返回 `<root>/go.work`（避免向上层目录意外拾取无关的 `go.work`）；
    - 否则返回 `"off"`。
  - `stack up` / `stack restart` / `stack test` / `stack lint` / `stack env` / `stack ide` / `stack watch` 均统一使用 `resolveStackGoWork(root)`。
  - 单服务独立构建、`Makefile` 与 CI 仍保持 `GOWORK=off`。
- **重构 `goairix stack link <caller> <peer>`**：
  - **绝不再向 `<caller>/go.mod` 写入任何本地 `replace`**。
  - 自动刷新工作区 `go.work`，确保 `./<caller>`、`./<peer>`、`./<peer>/api` 均在 `use` 列表中。
  - 读取 `peer` 仓库最新的 `api/v*` 标签：
    - 存在已发布标签（如 `api/v0.1.0`）时，写入真实 `require <peer-mod>/api v0.1.0`；
    - 尚未发布时，写入开发期占位 `require <peer-mod>/api v0.0.0`（本地开发由 `go.work` 解析，零网络依赖），并明确提示发版前先执行 `goairix proto release` + `goairix stack proto sync`。
  - `--unlink` 移除 `<caller>/go.mod` 中对应的 `require`（若残留历史本地 `replace` 一并清理）并刷新 `go.work` 与 `AGENTS.md`。
  - `stack routes` 和工作区 `AGENTS.md` 改为从 `<caller>/go.mod` 的 `require <peer-mod>/api` 识别跨服务 gRPC 调用拓扑。

### 2.2 Proto 契约版本管理闭环

- **`goairix proto status [--json]`**（服务根目录）
  - 展示当前 `grpc-server` 服务的 `api/` 模块路径、最新 `api/v*` 标签、自上次标签以来 `api/` 下的未发布提交数、以及 `api/` 是否有未提交改动。
- **`goairix proto release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]`**（服务根目录）
  - 校验 `api/` 目录无未提交改动（确保 proto 与生成的 `.pb.go` 均已提交）。
  - 执行 `buf lint`（如存在 `buf.yaml`）。
  - 若存在前一个 `api/v*` 标签且未传 `--skip-breaking`，执行 `buf breaking --against '.git#tag=api/v<latest>,subdir=api'`；检测到破坏性变更时阻止 `patch`/`minor` 发布并提示原因。
  - 按 SemVer 计算下一版本号（首次发布默认 `api/v0.1.0`），创建附注标签 `api/vX.Y.Z`（`--dry-run` 仅预览不打标），并打印推送命令 `git push origin api/vX.Y.Z`。
- **`goairix stack proto status [--json]`**（工作区根目录）
  - 汇总全工作区每个 `grpc-server` 服务的契约版本状态 + 每个调用方服务对工作区内 `*/api` 模块的依赖版本，明确标出 `dev-placeholder (v0.0.0)`、`outdated`、`up-to-date`、`local-replace`。
- **`goairix stack proto sync [peer...] [--dry-run]`**（工作区根目录）
  - 按工作区内各 `grpc-server` 服务最新的 `api/v*` 标签，批量更新所有调用方 `go.mod` 中的 `require <peer-mod>/api vX.Y.Z`（顺便自动清理历史遗留的相对路径 `replace`），并刷新工作区 `go.work` 与 `AGENTS.md`。

### 2.3 `goairix check` 与 `pre-commit` 红线守卫

- **`goairix check`（含 `--staged` / `pre-commit`）与 `goairix stack check`**：
  - **Error（阻断提交与体检失败）**：检测服务 `go.mod` 中任何指向本地相对路径的 `replace`（如 `=> ../passport/api` 或 `=> ./foo`），给出清晰修复提示。
  - **Warning（不阻断开发，但醒目提醒）**：检测服务 `go.mod` 中指向 `*/api` 的 `v0.0.0` 开发期占位版本，提醒发版前执行 `goairix proto release` 与 `goairix stack proto sync`。
