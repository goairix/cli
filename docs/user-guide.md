# Goairix CLI 使用手册

从零开始可以先创建一个 HTTP 服务，再为它添加组件和业务模块。需要在本机联调多个微服务时，新建一个独立的 stack 工作区目录，统一管理多仓库源码、本地端口、本机托管网关与可选的单节点 etcd 底座。

[安装与命令速查](#安装与命令速查) · [命令补全](#命令补全) · [创建服务](#创建服务) · [选择和追加组件](#选择和追加组件) · [添加业务模块](#添加业务模块) · [本地多微服务工作区](#本地多微服务工作区) · [IDE 断点调试与日常排查](#ide-断点调试与日常排查)

## 安装与命令速查

生成服务需要 macOS、Linux 或 Windows x64、Git，以及能下载 Go 模块和生成工具的网络或缓存。服务模板要求 Go 1.26.11 或更高版本。纯本机静态联调多个微服务**无需 Docker**；仅在启用本地单节点 `etcd`（或可选 `etcd-manager` UI）时需要运行中的 Docker 与 `docker compose`。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix version
goairix help
```

安装位置由 `go env GOBIN` 决定。该值为空时，将 `$(go env GOPATH)/bin` 加入 `PATH`。`goairix version` 同时显示 CLI 版本、内置模板版本、SHA-256 和对应的 app 提交。

| 工作目录 | 命令 | 作用 |
| --- | --- | --- |
| 任意目录 | `goairix completion <zsh\|bash\|powershell>` | 输出对应 shell 的 Tab 补全脚本 |
| 任意目录 | `goairix version [--json]` | 查看 CLI 和模板版本（可选 JSON 输出） |
| 任意已有目录 | `goairix skill install [--dir <path>] [--update]` | 安装或覆盖升级项目级 AI 技能，默认写入当前目录 |
| 任意目录 | `goairix doctor [--json]` | 诊断本机开发工具链（Go/Git/wire/golangci-lint/buf/Docker） |
| 服务的父目录 | `goairix new <name> --go-module <path> [--components <list>] [--dry-run]` | 创建一个独立服务 |
| 服务根目录 | `goairix add <component...> [--dry-run]` | 追加一个或多个组件 |
| 服务根目录 | `goairix upgrade [--dry-run]` | 基于三方合并将服务框架层安全升级到最新模板（保护业务改动） |
| 服务根目录 | `goairix module add <name> [--dry-run] [--no-wire]` | 创建 DDD 业务模块并自动注册到 `internal/di/module.go` |
| 服务根目录 | `goairix dev [--config <path>] [--no-watch]` | 本机热重载运行当前服务 |
| 服务根目录 | `goairix gen` | 统一执行 Wire 与（若启用 `grpc-server`）Buf Proto 生成 |
| 服务根目录 | `goairix check [--json]` | 检查 DDD 分层依赖红线、模板版本、AI 技能与 Hooks 状态 |
| stack 的父目录 | `goairix stack init <name> [--go-module-prefix <prefix>]` | 创建本地多微服务开发工作区清单（`schemaVersion: 2`） |
| stack 根目录 | `goairix stack service add <path> [--as <alias>] [--repo ... --branch ...] [--dry-run]` | 登记已有服务 |
| stack 根目录 | `goairix stack service new <name> [--go-module <path>] [--components <list>] [--dir <path>] [--dry-run]` | 生成服务并登记 |
| stack 根目录 | `goairix stack service remove <alias>` | 从清单移除服务登记（保留源码目录） |
| stack 根目录 | `goairix stack sync` | 拉齐工作区中缺失的服务/网关 Git 仓库 |
| stack 根目录 | `goairix stack up [alias...] [--exclude <list>] [--watch]` | 本机原生启动工作区服务与网关（`--watch` 开启热重载） |
| stack 根目录 | `goairix stack restart <alias\|gateway>` | 秒级重新编译并重启单个服务或托管网关 |
| stack 根目录 | `goairix stack status [--json]` | 查看工作区服务运行状态、本地端口、路由与 Git 状态 |
| stack 根目录 | `goairix stack logs [target] [-f\|--follow] [--tail <n>]` | 查看单个服务、网关、etcd 或聚合日志 |
| stack 根目录 | `goairix stack env <alias\|gateway> [--format shell\|env\|json]` | 输出供本机独立运行或 IDE 断点调试使用的参数和环境变量 |
| stack 根目录 | `goairix stack test\|lint\|gen [alias...]` | 批量对工作区全部或指定服务运行测试、Lint 或代码生成 |
| stack 根目录 | `goairix stack check [--json]` | 全工作区巡检 DDD 分层合规性、模板版本与 `goairix/*` 依赖漂移 |
| stack 根目录 | `goairix stack down [--clean]` | 停止本地进程与底座（`--clean` 同时清理本地数据与缓存） |

交互模式按回车接受方括号中的默认值，可用退格键修改输入，按 Ctrl+C 退出向导。自动化脚本使用完整参数。表中 `[ ]` 表示可选参数，执行时省略方括号。

### 在 Windows PowerShell 中运行

在本地 NTFS 工作目录使用 Go 1.26.11 或更高版本及 Git for Windows。确保 PowerShell 能找到 `git.exe` 和 `go.exe`。CLI 会调用 Git 自带的 shell 运行模板生成器。

```powershell
goairix new greeter --go-module example.com/team/greeter --components http
Set-Location greeter
$env:GOWORK = 'off'
go run .
```

在另一个 PowerShell 窗口执行 `Invoke-RestMethod 'http://127.0.0.1:8080/v1/hello?name=Windows'`。维护已有项目时，可从项目目录运行 `goairix add health` 和 `goairix module add orders`。

`goairix new` 会为新项目安装 Git 钩子。重新克隆带有该安装脚本的项目后，在项目根目录运行 `.\scripts\install-hooks.cmd` 即可重新安装，PowerShell 和 CMD 均可使用。

### 选择 stack 的 Go 工具链

交互运行 `goairix stack service new` 时，CLI 列出本机满足最低版本的 Go SDK，显示版本和安装路径。输入对应编号即可使用该版本。直接回车或输入 `0`、没有合适的本机版本，或使用非交互命令时，CLI 使用工作区私有的 `.go/go1.26.11.<系统>-<架构>/` 工具链，不会修改终端默认的 Go 配置。

`stack service new` 还会将选用的 SDK 路径写入服务根目录被 Git 忽略的 `.goairix.local.mk`。后续在服务根目录执行 `make test`、`make init` 等命令时自动选用对应 Go 版本。

### 命令补全

**zsh**：

```zsh
(( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }
source <(goairix completion zsh)
```

**Bash**：

```bash
eval "$(goairix completion bash)"
bind 'set show-all-if-ambiguous on'
```

**PowerShell**：

```powershell
goairix completion powershell | Out-String | Invoke-Expression
```

输入完整命令后留一个空格再按 **Tab**，可补全子命令、组件名、`stack up / restart / logs / env / service remove` 中的服务别名以及 `--exclude` / `--format` 选项值。

### 让 AI agent 使用 CLI

`goairix new`、`goairix stack init` 和 `goairix stack service new` 都会把技能安装到新项目根目录的 `.agents/skills/goairix-cli/SKILL.md`。[查看技能内容](../skills/goairix-cli/SKILL.md)

在已有目录中可以单独安装：

```sh
goairix skill install
goairix skill install --dir ./catalog
```

### 中文提示

`--lang=zh` 只对本次命令生效，也可设置环境变量 `GOAIRIX_LANG=zh`（或 `en`）作为默认语言。确认问题支持输入“是”“否”或 `yes`、`no`。

## 创建服务

在存放项目的父目录运行以下命令：

```sh
goairix new greeter --go-module example.com/team/greeter --components http --dry-run
goairix new greeter --go-module example.com/team/greeter --components http
cd greeter
GOWORK=off go run .
```

在另一个终端请求 `curl -sS 'http://127.0.0.1:8080/v1/hello?name=Goairix'`。

| 生成项目中的路径 | 开发时在哪里改 |
| --- | --- |
| `main.go`、`cmd/app/` | 服务启动、配置路径和优雅关闭 |
| `configs/config.yaml`、`.env.example` | 监听地址、组件开关和环境变量示例 |
| `internal/interfaces/` | 所选协议的入站适配器，HTTP 请求在这里交给应用层 |
| `internal/application/hello/` | Hello 用例及输入、输出 DTO |
| `internal/domain/hello/` | 领域模型、领域服务和仓储契约 |
| `internal/infrastructure/` | 仓储实现、配置加载、外部资源和监听器 |
| `internal/di/` | Wire 入口 `initApp`、基础设施 provider 及业务模块集合 |
| `api/` | 选择 `grpc-server` 时生成的独立契约模块，包含 proto 和 Go 绑定 |

## 选择和追加组件

`goairix new` 和 `goairix stack service new` 默认使用 `base`（`http` 和 `health`），`--components=full` 一次选中全部组件（与 `goairix/app` 一致）。

| 组件 | 何时选择 |
| --- | --- |
| `http`、`websocket`、`health` | 提供 HTTP API、WebSocket 服务或独立健康监听 |
| `grpc-server`、`grpc-client` | 对外提供 gRPC 方法或调用下游；`grpc` 为同时选择两者的简写 |
| `gateway` | 让服务的 HTTP 实例接入网关，自动包含 `http` |
| `registry` | 启用 gRPC 实例注册或发现，需同时选择 `grpc-server` 或 `grpc-client` |
| `database`、`redis`、`storage` | 使用数据库、Redis 缓存或文件存储 |
| `mq` | 发布和消费消息（内存驱动可在单进程验证 Hello 事件） |
| `config-center`、`observability` | 从静态文件或 etcd 加载配置，或通过 OpenTelemetry 上报遥测 |
| `full` | 简写别名，一次选中全部组件 |

在含有 `.goairix.yaml` 的服务根目录可随时增量追加组件：

```sh
goairix add health redis --dry-run
goairix add health redis
```

## 添加业务模块

在服务根目录创建业务模块（小写字母开头）：

```sh
goairix module add user --dry-run
goairix module add user
```

生成内容覆盖领域层、应用层、对应协议适配器及 `internal/di/modules/user.go`，并自动通过 AST 将 `modules.UserModuleSet` 注册到 `internal/di/module.go`（默认自动尝试执行 `wire`，可用 `--no-wire` 跳过）。

## 日常开发与规范治理

```sh
# 诊断本机工具链环境
goairix doctor

# 单服务本机热重载开发（编译失败自动保留旧进程）
goairix dev

# 统一执行 Wire 与 Proto 代码生成
goairix gen

# 检查 DDD 分层依赖红线、模板版本与规范状态
goairix check

# 安全升级旧项目模板到最新对齐 app 的基线（三方合并，保护业务代码）
goairix upgrade --dry-run
goairix upgrade
```

在多微服务工作区根目录可执行跨服务统一开发与巡检：

```sh
goairix stack up --watch     # 多服务文件监听热重载
goairix stack test           # 批量测试工作区服务
goairix stack lint           # 批量 Lint
goairix stack gen            # 批量生成 Wire / Proto
goairix stack check          # 巡检全工作区 DDD 合规性与 goairix/* 依赖漂移
```

## 本地多微服务工作区

`goairix stack`（`schemaVersion: 2`）用于把本地多个独立仓库的 Goairix 微服务组织成统一开发工作区。

### 初始化工作区

```sh
goairix --lang=zh stack init shop-dev --go-module-prefix example.com/team --go-proxy https://goproxy.cn,direct --infra etcd,postgres,redis,rabbitmq
cd shop-dev
```

一份典型的 `goairix.stack.yaml`（`schemaVersion: 2`）：

```yaml
schemaVersion: 2
name: shop-dev
goModulePrefix: example.com/team
goProxy: https://goproxy.cn,direct # 可选：工作区统一 GOPROXY（创建服务、编译、测试、构建镜像时自动生效）

infra:
  etcd:
    enabled: true        # 可选：启动本地单节点 etcd；纯 static 联调可设为 false（零 Docker 依赖）
    ui: false            # 可选（默认 false）：设为 true 启动 etcd-manager 方便浏览器查看 etcd 内容
    # uiImages:          # 可选：指定 etcd-manager 镜像；未指定或省略某一项时自动从官方仓库拉取源码构建
    #   backend: ghcr.io/your-org/etcd-manager-backend:v0.1.0
    #   frontend: ghcr.io/your-org/etcd-manager-frontend:v0.1.0
  postgres:
    enabled: true        # 可选：单节点 PostgreSQL，stack up 自动按服务名建库并注入 database.* 配置
    # external: false    # 设为 true 可连接已有外部实例（配合 host/port/username/password）
    # image: postgres:17-alpine
  redis:
    enabled: true        # 可选：单节点 Redis，自动注入 redis.{main,cache,mq} 与按服务隔离的 key_prefix
  rabbitmq:
    enabled: true        # 可选：单节点 RabbitMQ（含 15672 管理页面），自动注入 message_queue.amqp.*
  # mysql:
  #   enabled: true
  # minio:
  #   enabled: true

gateway:
  enabled: true
  listen: "127.0.0.1:8080"
  discovery: static      # static | registry

services:
  order:
    path: ./order
    repo: git@github.com:your-team/order.git
    branch: dev
    route: /api/order    # 简写路由（默认 stripPrefix: true）
    envFile: local/order.env
    overrideFile: local/order.override.yaml
    grpcClients:
      user:
        target: user     # 自动解析为同工作区 user 服务的本地 gRPC 地址
  user:
    path: ./user
    repo: git@github.com:your-team/user.git
    branch: dev
```

### 登记、新建、移除与同步服务

```sh
# 登记本机已有服务
goairix stack service add ../greeter --as greeter

# 在工作区内新建独立仓库服务并自动登记
goairix stack service new catalog --components http,grpc-server,config-center

# 团队其他成员检出工作区仓库后，一键拉齐缺失的服务/网关源码
goairix stack sync

# 从清单移除登记（保留本地源码目录）
goairix stack service remove greeter
```

### 本机启动、秒级重启与停止

```sh
# 启动本地底座（如启用）、托管网关和全部业务服务
goairix stack up

# 查看所有服务的 PID、自动分配端口、路由、健康状态与 Git 分支
goairix stack status

# 修改 catalog 代码或配置后，秒级重新编译并重启（编译失败保留旧进程）
goairix stack restart catalog

# 查看单个服务、网关、etcd 或聚合日志
goairix stack logs catalog -f
goairix stack logs -f

# 停止工作区（加 --clean 同时清空本地 etcd 数据卷与 .goairix/ 运行缓存）
goairix stack down
goairix stack down --clean
```

- **端口稳定分配**：未显式声明 `ports` 时，CLI 自动分配互不冲突的 `127.0.0.1` 端口并持久化在 `.goairix/ports.json`，重启工作区端口保持不变。
- **本地文件即真相**：业务服务的运行期配置合成在 `.goairix/run/<alias>.yaml`（由服务 `configs/config.yaml` + 可选 `overrideFile` + 工作区端口和发现地址合并生成）。启用 `configMode: etcd` 时，启动/重启自动将本地配置同步到单节点 etcd。
- **可选 `etcd-manager`**：如需可视化查看本地 etcd 中的键值和服务注册，将 `infra.etcd.ui` 设为 `true` 后重新运行 `goairix stack up`，再通过 `goairix stack status` 查看访问地址（初始管理员密码位于 `.goairix/etcd-manager/admin-password`）。可通过 `infra.etcd.uiImages.backend` / `infra.etcd.uiImages.frontend` 指定现成镜像；未指定时 CLI 自动从官方仓库拉取源码构建本地镜像并复用。

## IDE 断点调试与日常排查

想在 GoLand / VS Code 中对工作区内的 `order` 服务直接打断点调试，同时让 `gateway` 和 `user` 照常运行：

```sh
# 1. 启动除 order 之外的全部服务与网关（order 的端口和网关路由仍会自动就绪）
goairix stack up --exclude order

# 2. 查看 order 接入当前工作区所需的 -config 参数和环境变量
goairix stack env order
# 或输出为 JSON / env 格式：
goairix stack env order --format json
```

在 IDE 的 Run/Debug Configuration 中填入输出的 `-config` 参数和环境变量后直接启动 Debug，`goairix stack status` 会将其识别为 `external/IDE`（外部/IDE 运行中），发往网关的请求会直接命中 IDE 断点。
