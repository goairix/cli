# Goairix CLI 的 Windows 支持计划

首发平台为 Windows x64。开发者在 PowerShell 中运行 `goairix.exe`，使用 Git for Windows 和 Go 1.26.11 或更高版本创建与维护服务。Windows 11 x64 上的 Stack 使用 Docker Desktop 的 Linux 容器模式。Windows ARM64 待独立验证后再纳入发布范围。

已在 Windows Server 2025 x64 上使用 Go 1.26.11 和 Git for Windows 2.56.1 验证带中文和空格的项目路径、Git 提交钩子、克隆后的模块与 gRPC 组件添加、服务编译和 HTTP 请求。Stack 初始化、使用本机 SDK 创建并登记服务，以及中断恢复均已通过原生测试。[Windows CI](../.github/workflows/windows.yml) 在原生运行器上检查目录操作、恢复、SDK 及 PowerShell 创建服务流程。发布工作流使用该任务实际测试的可执行文件。Windows x64 的目录、SDK 和 PowerShell 服务创建测试已在 [GitHub 托管运行器](https://github.com/goairix/cli/actions/runs/48205715154) 上通过。

## v0.8.0-beta.2 发布包验证

GitHub 托管的 Windows x64 运行器直接下载发布页的 `.exe` 和模板包，核对 SHA-256、CLI 版本、模板版本及 app 提交，并用下载的 CLI 创建 HTTP 服务、追加模块和 gRPC、构建服务并请求 Hello 接口。测试还覆盖了 app 和模板项目的 Git 钩子，包括含空格的文件名、部分暂存的修改，以及拒绝无效提交信息和错误 Go 代码。[预发布版](https://github.com/goairix/cli/releases/tag/v0.8.0-beta.2) · [下载包复测记录](https://github.com/goairix/cli/actions/runs/48227411797)

在 Windows 11 x64 上校验 Beta 2 发布包的 SHA-256 后，使用该可执行文件和 Docker Desktop 的 Linux 容器模式（Engine 29.10.1、Compose 5.8.1）复测通过。覆盖含空格目录的 HTTP 部署、重复部署复用容器、业务服务与托管网关按需重载、编译失败时保留运行实例，以及服务移除和重复停止。结束时未发现残留测试容器。

## 一期 · 在 PowerShell 中创建和扩展服务

| 实施顺序 | 改动位置与要求 | Windows x64 验收 |
| --- | --- | --- |
| 1. 验证目录操作 | 在 `internal/scaffold` 为目录定位、候选目录发布和写锁实现 Windows 版本。先在本地 NTFS 上验证持有目录句柄时的重命名、目标已存在时的失败行为，以及清理时的目录身份检查。 | 两个进程同时创建同名项目，仅一个成功。已存在的空目录和非空目录均保留。替换候选目录后，清理操作须保留替换目录。等待写锁可取消，持锁进程退出后可重试。 |
| 2. 打通生成链路 | 从 `internal/scaffold/new.go` 的子进程入口显式调用 Git for Windows 自带的 shell。核对模板中生成器、工具缓存和 Git hooks 的路径、可执行文件后缀及换行，并覆盖锁定旧模板的生成入口。 | 在包含空格和中文的目录中，分别创建 HTTP 和含 gRPC 的服务。HTTP Hello 接口可访问，gRPC 代码可再次生成并构建，Git hook 可执行。 |
| 3. 验证已有项目 | 检查 `add` 和 `module add` 的临时副本、文件模式比较及写入恢复，覆盖 Windows 与 Unix 对执行位的不同处理。 | 在已有业务修改的项目上执行预览和实际追加。预览不写盘，追加后用户修改仍在，构建通过。中断后重试可恢复。验证 `skill install`、中文向导和 Ctrl+C。 |
| 4. 发布 x64 | 添加原生 Windows CI，将一期验收设为发布依赖。在现有 Release 工作流中生成 `goairix-windows-amd64.exe` 并纳入 `SHA256SUMS`。更新 README 和用户手册的 PowerShell 安装、运行示例及分期支持范围。 | 用待发布的二进制执行快速开始，核对校验和。现有 Ubuntu 测试及 macOS、Linux 构建继续通过。 |

一期优先验证第一步。若持有目录句柄会阻止发布，须先通过并发创建和目录替换测试，再确定句柄的打开与释放时机。

## 二期 · 在 Docker Desktop 中运行 Stack

| 实施顺序 | 改动位置与要求 | Windows x64 验收 |
| --- | --- | --- |
| 1. 恢复服务创建 | 为 `internal/stack/service_id_other.go` 所代表的平台缺口补充 Windows 实现，使用跨进程可复核的卷和目录文件标识。复用一期写锁。 | 中断 `stack service new` 后重试，服务仅登记一次。候选目录被替换时停止恢复并保留替换目录。 |
| 2. 支持两种 Go SDK 来源 | 在 `internal/stack/toolchain.go` 识别本机 `go.exe`，让生成子进程实际使用选定 SDK。在 `toolchain_download.go` 加入 Windows x64 ZIP 及其摘要，保留下载校验和缓存目录内容校验。 | 分别用本机 SDK 和托管 SDK 创建服务。重复运行可复用有效缓存，下载或缓存损坏时给出错误。 |
| 3. 验证挂载与私有目录 | 核对 Compose 配置、证书和状态文件挂载中的宿主机盘符与容器路径。为 `compose.go` 和 `manager.go` 中的私有目录权限检查提供 Windows ACL 等效判断。 | 在带空格的盘符路径执行 `stack init`、`service new`、`up --bootstrap`、`status`、`dev`、`down`。验证服务可访问、重建生效、状态可读，并拒绝权限过宽的私有目录。 |

在 Windows 11 x64、Docker Desktop（Linux 容器）、Engine 29.10.1 和 Compose 5.8.1 上完成了以下验收。

- HTTP 服务从含空格的路径构建并启动，实际请求验证了问候语和配置中的输入限制。连续执行两次 `stack up` 保持容器 ID 不变。
- `stack dev` 能按需重载业务服务和托管网关。相同输入复用运行实例。编译失败时旧服务继续响应，修正运行配置后可以恢复。
- 生命周期测试覆盖并发部署、端口冲突、删除单个服务、etcd 状态检查，以及清单移走后重复执行 `stack down`。

在配置好 Git for Windows、Go 和 Docker Desktop 的 Windows x64 开发机上，从 CLI 仓库运行现有的 Stack 端到端测试。测试会构建镜像并启动临时 Compose 项目。

```powershell
$env:GOWORK = 'off'
$env:GOAIRIX_STACK_E2E = '1'
go test -count=1 -timeout=120m -run '^(TestStackLifecycleRecovery|TestStackDevOnlyAppliesOnCommand)$' ./tests/stack
# 单独运行含空格目录的 HTTP 部署主用例。
go test -count=1 -timeout=60m -run '^TestStackHTTP$/^$' ./tests/stack
```
