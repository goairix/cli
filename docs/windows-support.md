# Goairix CLI 的 Windows 支持说明

首发平台为 Windows x64。开发者在 PowerShell（推荐使用 Windows Terminal）中运行 `goairix.exe`，配合 Git for Windows 与 Go 1.26.11 或更高版本完成单服务与多微服务工作区（`schemaVersion: 2`）的日常开发。Windows ARM64 待独立验证后再纳入正式发布矩阵。

- **纯静态多服务联调零 Docker 依赖**：`goairix stack`（`schemaVersion: 2`）默认以**本机原生进程**编译和运行业务服务与托管网关，不依赖 Docker 容器。
- **可选单节点中间件容器**：在 `goairix.stack.yaml` 的 `infra` 下启用本地 `etcd`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio` 时，需使用 Docker Desktop 的 Linux 容器模式；也可将对应中间件标记为 `external: true` 连接已有外部实例。

## CI 与发布验证范围

[Windows CI](../.github/workflows/windows.yml) 在 GitHub 托管的 `windows-latest`（x64）运行器上执行两层门禁，并作为 [Release 工作流](../.github/workflows/release.yml) 的强依赖（发布工作流直接打包并校验该任务验证通过的 `goairix-windows-amd64.exe`）：

1. **全量单元测试（`go test -count=1 ./internal/... ./cmd/...`）**：
   - `internal/scaffold`：NTFS 目录锁、候选目录原子发布与恢复、中文与含空格路径生成、模板三方合并与升级、历史模板包缓存。
   - `internal/stack`：本机原生进程启停与重启（Win32 `OpenProcess` / `GetExitCodeProcess` 存活检测 + `taskkill /T` 进程树停止）、`pids.json` 并发读写安全、`go.work` 跨服务联调与 `proto release` / `stack proto sync`、`stack dash` 渲染与定时尺寸刷新、`stack ide`（VS Code / GoLand 配置生成与 Windows 启动器查找）、私有 Go SDK 下载与校验。
   - `internal/cli` & `internal/check`：命令补全、双语向导、JSON 输出契约、DDD 分层检查与 `go.mod` 红线校验。
2. **PowerShell 端到端链路**：
   - 在含中文与空格的目录中运行 `goairix --lang=zh new`、`module add`、`add grpc-server`、`skill install`、克隆后 `.\scripts\install-hooks.cmd` 重装 Git 钩子、编译运行并验证 HTTP `/v1/hello` 响应。
   - 使用 [windows-hooks.ps1](../tests/integration/windows-hooks.ps1) 验证暂存区提交钩子（含空格文件名、部分暂存、非法提交信息与错误 Go 代码拦截）。

## 一期 · 单服务创建与维护（已完成）

| 能力 | 实现与平台适配 | 验收要点 |
| --- | --- | --- |
| 目录锁与原子发布 | `internal/scaffold/apply_lock_windows.go`（NTFS `CreateMutexEx` 跨进程目录锁）与 `publish_windows.go` | 并发创建同名项目仅一个成功；已存在目录与替换目录均不被破坏；写锁支持取消与崩溃恢复 |
| 代码生成与 Git Hooks | 显式调用 Git for Windows 自带 shell 运行生成器；提供 `scripts/install-hooks.cmd` 供 PowerShell / CMD 使用 | 含空格和中文路径下创建 HTTP / gRPC 服务、二次代码生成、构建与 Git 钩子执行均通过 |
| 已有项目扩展与升级 | `add`、`upgrade`、`module add`、`proto new/status/release` 自动处理 CRLF/LF 换行与 Windows 执行位差异 | 预览不写盘；三方合并保留业务修改；中断后重试可自动恢复 |

## 二期 · 本地多微服务工作区（`schemaVersion: 2`，本机原生运行）

| 能力 | 实现与平台适配 | 说明与验收要点 |
| --- | --- | --- |
| 服务创建与中断恢复 | `internal/stack/service_id_windows.go`（NTFS 卷与文件索引标识）+ 复用一期跨进程目录锁 | 中断 `stack service new` 后重试仅登记一次；候选目录被替换时自动停止恢复 |
| 双来源 Go SDK 管理 | `internal/stack/toolchain.go` 识别本机 `go.exe`；`toolchain_download.go` 内置 `windows-amd64` ZIP 与 dirhash 校验 | 支持本机 SDK 与工作区私有 `.go/` SDK，重复运行复用已校验缓存，损坏时报错拦截 |
| 本机原生进程生命周期 | `internal/stack/runner_windows.go` 使用 `CREATE_NEW_PROCESS_GROUP` 后台拉起、Win32 API 检测存活、`taskkill /PID /T` 优雅终止 | `stack up` / `restart` / `status` / `logs` / `down` 无需 Docker 即可本机联调；编译失败保留旧进程 |
| 工作区 `go.work` + IDE 调试 | `stack link` / `stack proto sync` 生成工作区 `go.work`；`stack ide vscode\|goland --open` 支持 `.cmd` 及常见 Windows 安装路径 | 支持在 VS Code / GoLand 中直接打断点调试单服务（`stack up --exclude <alias>`） |
| 交互控制台 `stack dash` | `dash_resize_other.go` 定时检测控制台尺寸变化；建议在 Windows Terminal（支持 ANSI 虚拟终端）下使用 | 支持分栏日志、搜索、折行/水平滚动、快捷启停；完整日志文件查看优先使用 `$PAGER` / `less`（Git for Windows 自带），未安装时回退 `more` |
| 可选本地中间件容器 | 启用 `infra.{etcd,postgres,mysql,redis,rabbitmq,minio}` 时通过 Docker Desktop（Linux 容器模式）运行 `docker compose` | 自动建库、端口映射与 `stack open` / `stack shell` 直连；也可设 `external: true` 免 Docker |

## 在 Windows 开发机本地复测

在安装好 Git for Windows 与 Go 1.26.11+ 的 PowerShell 环境中，可在 `cli/` 根目录执行：

```powershell
$env:GOWORK = 'off'
# 运行全部单元测试（含本机原生 stack 生命周期、并发 PID 锁与 Windows 适配）
go test -count=1 -timeout=20m ./internal/... ./cmd/...

# 运行 stack 集成测试
go test -count=1 -timeout=30m ./tests/stack/...
```
