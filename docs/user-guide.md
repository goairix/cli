# Goairix CLI 使用手册

从零开始可以先创建一个 HTTP 服务，再为它添加组件和业务模块。需要在本机联调多个微服务时，新建一个独立的 stack 工作区目录，统一管理多仓库源码、本地端口、本机托管网关与可选的单节点 etcd 底座。

[安装与命令速查](#安装与命令速查) · [命令补全](#命令补全) · [创建服务](#创建服务) · [选择和追加组件](#选择和追加组件) · [添加业务模块](#添加业务模块) · [本地多微服务工作区](#本地多微服务工作区) · [容器镜像构建](#容器镜像构建) · [IDE 断点调试与日常排查](#ide-断点调试与日常排查)

## 安装与命令速查

生成服务需要 macOS、Linux 或 Windows x64、Git，以及能下载 Go 模块和生成工具的网络或缓存。服务模板要求 Go 1.26.11 或更高版本。纯本机静态联调多个微服务**无需 Docker**；仅在启用本地单节点 `etcd` 或可选本地开发中间件（`postgres` / `mysql` / `redis` / `rabbitmq` / `minio`）时需要运行中的 Docker 与 `docker compose`。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix version
goairix help
```

也可直接从 [GitHub Releases](https://github.com/goairix/cli/releases) 下载对应平台的预编译二进制（`goairix-<os>-<arch>` / `goairix-windows-amd64.exe`），并通过 `SHA256SUMS` 与 `gh attestation verify goairix-<os>-<arch> --repo goairix/cli` 校验完整性与构建溯源。

安装位置由 `go env GOBIN` 决定。该值为空时，将 `$(go env GOPATH)/bin` 加入 `PATH`。`goairix version` 同时显示 CLI 版本、内置模板版本、SHA-256 和对应的 app 提交。

| 工作目录 | 命令 | 作用 |
| --- | --- | --- |
| 任意目录 | `goairix completion <zsh\|bash\|powershell>` | 输出对应 shell 的 Tab 补全脚本 |
| 任意目录 | `goairix version [--json]` | 查看 CLI 和模板版本（可选 JSON 输出） |
| 任意已有目录 | `goairix skill install [--dir <path>] [--update]` | 安装或覆盖升级项目级 AI 技能，默认写入当前目录 |
| 任意目录 | `goairix doctor [--json]` | 诊断本机开发工具链（Go/Git/wire/golangci-lint/buf/Docker） |
| 任意目录 | `goairix context [--json]` | 输出当前工作区或服务的聚合只读上下文快照（适合 AI Agent 一次获取全局状态） |
| 服务的父目录 | `goairix new <name> --go-module <path> [--components <list>] [--dry-run]` | 创建一个独立服务 |
| 服务根目录 | `goairix add <component...> [--dry-run]` | 追加一个或多个组件 |
| 服务根目录 | `goairix upgrade [--dry-run]` | 基于三方合并将服务框架层安全升级到最新模板（保护业务改动） |
| 服务根目录 | `goairix module add <name> [--with-repo] [--dry-run] [--no-wire]` | 创建 DDD 业务模块（含仓储层）并自动注册到 `internal/di/module.go` |
| 服务根目录 | `goairix proto new <name> [--dry-run] [--no-gen]` | 创建符合 Buf 规范的 gRPC Proto 契约并自动生成代码 |
| 服务根目录 | `goairix proto status [--json]` / `release [patch\|minor\|major\|vX.Y.Z]` | 查看契约版本状态；自动 `buf lint` + `buf breaking` 检查并打 `api/vX.Y.Z` 标签 |
| 服务根目录 | `goairix dev [--config <path>] [--no-watch]` | 本机热重载运行当前服务 |
| 服务根目录 | `goairix build [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--dry-run] [--json]` | 构建当前服务容器镜像（默认本机架构，支持多架构 Buildx、私有基础镜像与 `--secret`/`--ssh` 私有依赖鉴权） |
| 服务根目录 | `goairix gen` | 统一执行 Buf Proto（若启用 `grpc-server`）与 Wire 代码生成 |
| 服务根目录 | `goairix check [--staged] [--json]` | 检查 DDD 分层红线、禁止跨仓库 `go.mod replace`（`--staged` 已接入 `pre-commit`）、模板与规范状态 |
| stack 的父目录 | `goairix stack init <name> [--go-version <ver>] [--go-module-prefix <prefix>] [--go-proxy <url>] [--infra <list>] [--database <name>]` | 创建本地多微服务开发工作区清单（`schemaVersion: 2`）与工作区 `AGENTS.md`/`GEMINI.md`/`CLAUDE.md` |
| stack 根目录 | `goairix stack go [status\|list\|use\|install\|env\|clean]` | 查看、安装、切换或清理工作区 Go 工具链（本机 SDK 或 `.go/` 私有 SDK）并同步服务绑定 |
| stack 根目录 | `goairix stack gateway add\|remove` | 在已有工作区启用（默认前缀 `/v1`）或移除本地托管 HTTP 网关 |
| stack 根目录 | `goairix stack service add <path> [--as <alias>] [--repo ... --branch ...] [--dry-run]` | 登记已有服务并同步工作区拓扑 |
| stack 根目录 | `goairix stack service new <name> [--go-module <path>] [--components <list>] [--dir <path>] [--dry-run]` | 生成服务、完成首次提交、登记并同步工作区拓扑 |
| stack 根目录 | `goairix stack service remove <alias>` | 从清单移除服务登记（保留源码目录）并同步工作区拓扑 |
| stack 根目录 | `goairix stack sync` | 拉齐缺失的服务/网关 Git 仓库，并刷新工作区 `AGENTS.md` 拓扑 |
| stack 根目录 | `goairix stack up [alias...] [--exclude <list>] [--watch]` | 本机原生启动工作区服务、中间件与网关（`--watch` 开启热重载控制台） |
| stack 根目录 | `goairix stack dash [alias...] [--tail <n>]` | 打开全屏交互式分栏控制台（实时日志折行/分页器、路由、配置、中间件与启停） |
| stack 根目录 | `goairix stack web [--listen <addr>] [--no-browser]` | 启动内置本地 Web 管理控制台（总览启停、SSE 实时日志、SVG 拓扑、中间件、环境变量、巡检与 Go 工具链） |
| stack 根目录 | `goairix stack restart <alias\|gateway>` | 秒级重新编译并重启单个服务或托管网关 |
| stack 根目录 | `goairix stack status [--json]` | 查看工作区服务运行状态、本地端口、路由与 Git 状态 |
| stack 根目录 | `goairix stack routes [--json]` | 查看网关 HTTP 路由映射、服务直连端口与 gRPC 调用拓扑 |
| stack 根目录 | `goairix stack context [--json]` | 输出工作区完整只读上下文快照（状态、路由、组件、Proto 契约、规范体检与告警） |
| stack 根目录 | `goairix stack logs [target] [-f\|--follow] [--tail <n>]` | 查看单个服务、网关、本地中间件或聚合日志 |
| stack 根目录 | `goairix stack link [<caller> <peer>] [--static] [--unlink]` | 一键关联/解除跨服务 `api` 契约（通过工作区 `go.work` 解析，不污染服务 `go.mod`） |
| stack 根目录 | `goairix stack proto status [--json]` / `sync [peer...] [--dry-run]` | 查看全工作区 Proto 契约版本状态，并批量对齐调用方 `go.mod` 到最新 `api/v*` 标签 |
| stack 根目录 | `goairix stack ide <vscode\|goland\|all> [--open]` | 生成 VS Code / GoLand 断点调试配置（`--open` 自动打开工作区） |
| stack 根目录 | `goairix stack open [gateway\|etcd\|rabbitmq\|minio]` | 打开网关或中间件 Web 控制台并打印登录凭据 |
| stack 根目录 | `goairix stack shell <postgres\|mysql\|redis> [alias]` | 直接进入本地中间件交互终端（自动选库） |
| stack 根目录 | `goairix stack env <alias\|gateway> [--format shell\|env\|json]` | 输出供本机独立运行或 IDE 断点调试使用的参数和环境变量 |
| stack 根目录 | `goairix stack test\|lint\|gen [alias...]` | 批量对工作区全部或指定服务运行测试、Lint 或代码生成 |
| stack 根目录 | `goairix stack build [alias...] [--tag <tag>] [--platform <list>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--dry-run] [--json]` | 构建工作区全部或指定服务/网关容器镜像（支持 `goairix.stack.yaml` 中 `image` 命名格式、架构、私有基础镜像与 `--secret`/`--ssh` 配置） |
| stack 根目录 | `goairix stack check [--json]` | 全工作区巡检 DDD 分层合规性、模板版本与 `goairix/*` 依赖漂移 |
| stack 根目录 | `goairix stack upgrade [alias...] [--dry-run]` | 批量将工作区内服务安全升级到最新对齐 `app` 的模板 |
| stack 根目录 | `goairix stack deps sync [alias...] [--dry-run]` | 统一对齐工作区内全部服务的 `github.com/goairix/*` 依赖版本 |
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

输入完整命令后留一个空格再按 **Tab**，可补全子命令、组件名、`stack up / restart / logs / env / build / service remove` 中的服务别名（含 `gateway`）以及 `--exclude` / `--format` / `--platform` 等选项值。

### 让 AI agent 使用 CLI 与理解工作区

- **CLI 技能**：`goairix new`、`goairix stack init` 和 `goairix stack service new` 都会把技能安装到项目根目录的 `.agents/skills/goairix-cli/SKILL.md`。[查看技能内容](../skills/goairix-cli/SKILL.md)
- **工作区级指南与拓扑**：`goairix stack init` 会在工作区根目录生成独立的 `AGENTS.md`（面向整个工作区，与单个服务内部的 `AGENTS.md` 区分开）以及分别引用 `@./AGENTS.md` 的 `GEMINI.md` 和 `CLAUDE.md`。其中 `<!-- goairix:topology:start -->` 至 `<!-- goairix:topology:end -->` 标记块由 CLI 在 `stack service new/add/remove`、`stack link`、`stack sync` 时自动更新服务列表、中间件与调用拓扑，标记块外的团队自定义说明不会被覆盖。

在已有目录中可以单独安装或升级 CLI 技能：

```sh
goairix skill install
goairix skill install --update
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

> 新建服务时会自动执行 `git init -b main`、安装 Git hooks；若本机已配置 Git 身份（`user.name` / `user.email`），会自动完成干净的首次提交（`chore(init): initialize <name> service`，本地 `.goairix.local.mk` 已被忽略），避免新建完出现大量未跟踪文件。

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

生成内容覆盖领域层、应用层、对应协议适配器及 `internal/di/modules/user.go`，并自动通过 AST 将 `modules.UserModuleSet` 注册到 `internal/di/module.go`（默认自动尝试执行 `wire`，可用 `--no-wire` 跳过）。启用 `database` 组件时会自动生成领域仓储接口、持久化实体与 SQL 仓储实现并注入应用服务；未启用 `database` 时可传 `--with-repo` 生成内存仓储桩。

### 新增 gRPC Proto 契约

在启用了 `grpc-server` 的服务根目录运行：

```sh
goairix proto new account --dry-run
goairix proto new account
```

命令会在 `api/proto/account/v1/` 生成符合 Buf 规范的 `.proto` 文件（文件名带项目唯一前缀以避免跨服务 Proto 描述符冲突），并自动执行 `goairix gen` 生成 Go 绑定代码。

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
# 如在内网/镜像环境无法直连 GitHub Releases，可通过 GOAIRIX_TEMPLATE_BASE_URL 指定历史模板包镜像基址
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

一份典型的 `goairix.stack.yaml`（`schemaVersion: 2`；全字段带注释参考见 [docs/goairix.stack.example.yaml](goairix.stack.example.yaml)）：

```yaml
schemaVersion: 2
name: shop-dev
goVersion: "1.26.11"                # 可选：工作区目标 Go 版本（>= 1.26.11），配合 `goairix stack go` 管理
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
  routePrefix: /v1       # 可选：全局入口前缀（匹配业务路由前剥离）
  discovery: registry    # registry | static（开启 etcd 时推荐 registry）
  configMode: etcd       # etcd | local（开启 etcd 时默认 etcd）

image:                   # 可选：用于 `goairix stack build` 的镜像命名、标签规则、架构与私有基础镜像配置
  registry: harbor.corp.internal/shop
  format: "{registry}/{workspace}-{service}:{tag}"
  tag: dev-{timestamp}   # 支持字面量、预设规则（timestamp/git-sha/branch-sha 等）或 {placeholder} 模板
  builderImage: harbor.corp.internal/base/golang:1.26.11-alpine
  runtimeImage: harbor.corp.internal/base/alpine:3.21
  alpineMirror: mirrors.aliyun.com

services:
  order:
    path: ./order
    repo: git@github.com:your-team/order.git
    branch: dev
    route: /api/order    # 简写路由（默认 stripPrefix: true）
    configMode: etcd
    envFile: local/order.env
    overrideFile: local/order.override.yaml
    # 开启 etcd 注册中心后无需手写 grpcClients，业务代码直接 clients.Dial("user.<Service>") 即可零配置发现；
    # 仅在未开 etcd 的纯静态模式或需要显式覆盖目标地址时配置：
    # grpcClients:
    #   user:
    #     target: user
  user:
    path: ./user
    repo: git@github.com:your-team/user.git
    branch: dev
    route: /api/user
    configMode: etcd
```

### 跨服务 gRPC 联调（`go.work` + 零配置服务发现 + Proto 版本管理）

在工作区根目录运行 `goairix stack link` 通过工作区根目录的 `go.work`（已自动加入工作区 `.gitignore`）解析跨服务本地 `api/` 子模块，**不会向服务 `go.mod` 写入跨仓库 `replace`**：

```sh
# 1. 本地联调：关联 order -> user 的 api 契约（走工作区 go.work；开启 etcd 时零配置发现）
goairix stack link order user

# 纯静态模式（或强制固定直连）可加 --static 写入 grpcClients
goairix stack link order user --static

# 查看当前工作区所有跨服务 api 契约关联 / 移除关联
goairix stack link
goairix stack link order user --unlink

# 2. 提测/发版前发布契约标签并对齐调用方 go.mod 版本：
# 在提供方服务（user）中检查 buf lint / buf breaking 并打 api/v0.1.0 标签
(cd user && goairix proto status && goairix proto release)
# 推送标签后，在工作区一键把所有调用方 go.mod 更新到最新 api/v*（同时清理历史遗留本地 replace）
goairix stack proto status
goairix stack proto sync
```

开启本地 `etcd` 后，工作区会自动向带 `registry` 或 `grpc-client` 组件的服务注入 `etcd.grpc` 配置。`order` 业务代码直接调用 `clients.Dial("user.UserService")`（底层由 `rpc.ClientPool` 懒发现并复用连接池），无需在 `goairix.stack.yaml` 填 `grpcClients`，也无需修改 `cmd/app/app.go`。`goairix check`（及 `pre-commit` 钩子）会自动拦截服务 `go.mod` 中的跨仓库本地 `replace`（同仓库内子模块 `./api` 允许），并对未发布的 `v0.0.0` 外部契约占位给出提醒。

### 控制台（`stack web` / `stack dash`）与实用工具

```sh
# 启动内置本地 Web 管理控制台（默认 127.0.0.1:18800 并自动打开浏览器，Ctrl+C 退出不影响已运行服务）
goairix stack web

# 打开全屏终端分栏控制台（随时可 q 退出，不影响后台运行的服务）
goairix stack dash

# 查看网关路由、服务直连端口与 gRPC 调用拓扑
goairix stack routes

# 打开 Web 控制台（自动打印账号密码）
goairix stack open etcd
goairix stack open rabbitmq

# 直连本地数据库 / Redis 交互终端（支持按服务名自动选库）
goairix stack shell postgres order
goairix stack shell redis

# 批量升级工作区服务模板 / 对齐 goairix/* 依赖版本
goairix stack upgrade --dry-run
goairix stack deps sync --dry-run
```

`stack dash` 常用快捷键：`↑↓/jk` 或 `0-9` 切换服务/中间件，`Tab` 切换右侧视图（日志 / 路由 / 配置与环境 / 中间件），`/` 搜索日志，`E` 仅看 ERROR/WARN，`w` 开关自动折行，`<`/`>` 水平滚动，`g`/`G` 跳顶/回底，`v` 用系统分页器（`less`）查看全量原始日志文件，`r`/`u`/`x` 重启/启动/停止选中服务，`o` 打开 Web 控制台，`?` 查看帮助，`q` 退出。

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
- **本地基准 + 增量补齐（不覆盖 etcd 已有配置）**：业务服务的本地运行期基准配置合成在 `.goairix/run/<alias>.yaml`（由服务 `configs/config.yaml` + 可选 `overrideFile` + 工作区端口和发现地址合并生成）。启用 `configMode: etcd` 时：首次 etcd 中无对应 Key 用本地基准初始化；后续启动/重启仅递归比对配置项，**只把本地新增且 etcd 中尚不存在的配置项补齐到 etcd，绝不覆盖你在 etcd / etcd-manager 中已修改的既有值**（如需重置，在 etcd-manager 删除对应 Key 后重启即可）。
- **可选 `etcd-manager`**：如需可视化查看本地 etcd 中的键值和服务注册，将 `infra.etcd.ui` 设为 `true` 后重新运行 `goairix stack up`，再通过 `goairix stack status` 查看访问地址（初始管理员密码位于 `.goairix/etcd-manager/admin-password`）。可通过 `infra.etcd.uiImages.backend` / `infra.etcd.uiImages.frontend` 指定现成镜像；未指定时 CLI 自动从官方仓库拉取源码构建本地镜像并复用。

## 容器镜像构建

新建服务（及最新模板升级后的已有服务）与 `goairix/gateway` 均自带多阶段生产 `Dockerfile`（默认非 root 运行、内置健康检查，并支持自定义基础镜像与 Alpine 源）。单体服务和 Stack 工作区均可通过 `goairix` 统一构建单架构或多架构容器镜像。

### 单体服务构建（`goairix build`）

```sh
# 1. 默认按当前构建机架构（linux/<GOARCH>）构建并加载到本地 Docker
goairix build

# 2. 预览最终镜像名与完整 docker 命令（支持 --json 输出供 CI 编排）
goairix build --tag git-sha --registry harbor.corp.internal/team --dry-run

# 3. 覆盖私有仓库基础镜像与 Alpine 软件源
goairix build --tag v1.0.0 \
  --builder-image harbor.corp.internal/base/golang:1.26.11-alpine \
  --runtime-image harbor.corp.internal/base/alpine:3.21 \
  --alpine-mirror mirrors.aliyun.com

# 4. 指定其他单架构或多架构（多架构通过 Buildx 构建，必须配合 --push 或 --output）
goairix build --platform linux/amd64 --tag v1.0.0
goairix build --platform linux/amd64,linux/arm64 --registry harbor.corp.internal/team --tag v1.0.0 --push
goairix build --platform all --tag v1.0.0 --output ./dist/images
```

> 架构支持简写：`amd64` → `linux/amd64`、`arm64` → `linux/arm64`、`all` → `linux/amd64,linux/arm64`。

### 标签生成规则（`image.tag` 与 `--tag`）

日常开发、测试环境与 CI 流水线可直接使用内置预设或 `{占位符}` 组合模板（同一批 `goairix stack build` 中所有服务共享同一个构建时间戳，确保批量发布的标签一致；分支名、`env` 值与 `git-tag` 会自动清洗为合法 OCI 标签字符，且 `git-tag` 优先匹配服务发布标签、跳过 `api/v*` 契约子模块标签）：

| 写法 | 类型 | 生成示例 |
| --- | --- | --- |
| `latest` / `v1.3.0` | 字面量 | `latest` / `v1.3.0` |
| `datetime` / `timestamp` | 预设（本地年月日时分秒 `YYYYMMDDHHmmss`） | `20261221123045` |
| `date` / `unix` | 预设（日期 `YYYYMMDD` / Unix 秒） | `20261221` / `1797827445` |
| `git-sha` / `git-tag` / `git-branch` | 预设（短哈希 / 最近标签 / 分支名） | `a1b2c3d` / `v1.3.0` / `feat-login` |
| `branch-sha` / `datetime-sha` / `timestamp-sha` | 组合预设 | `main-a1b2c3d` / `20261221123045-a1b2c3d` |
| `dev-{datetime}` | 自定义模板（YAML 中以 `{` 开头须加双引号） | `dev-20261221123045` |
| `"{branch}-{date}-{sha}{git-dirty}"` | 自定义模板（含脏工作区后缀 `-dirty`） | `feat-login-20261221-a1b2c3d-dirty` |
| `ci-{env:BUILD_NUMBER:-local}-{sha}` | 环境变量模板（支持 `:-默认值`） | `ci-42-a1b2c3d` 或 `ci-local-a1b2c3d` |

模板支持全部占位符：`{datetime}`、`{timestamp}`、`{date}`、`{time}`、`{unix}`、`{git-sha}` / `{sha}`、`{git-tag}`、`{git-branch}` / `{branch}`、`{git-dirty}`、`{service}`、`{workspace}`、`{env:VAR}` / `{env:VAR:-default}`。

### 工作区批量 / 按服务构建（`goairix stack build`）

在 `goairix.stack.yaml` 中统一定义镜像命名格式、默认架构与私有仓库基础镜像（全字段参考 [docs/goairix.stack.example.yaml](goairix.stack.example.yaml)）：

```yaml
image:
  registry: harbor.corp.internal/shop
  format: "{registry}/{workspace}-{service}:{tag}" # 占位符：{registry}/{workspace}/{service}/{app}/{tag}
  tag: git-sha
  platforms:
    - linux/amd64
  builderImage: harbor.corp.internal/base/golang:1.26.11-alpine
  runtimeImage: harbor.corp.internal/base/alpine:3.21
  alpineMirror: mirrors.aliyun.com
  buildArgs:
    APP_ENV: production
  secrets:                          # 可选：BuildKit --secret（用于拉取私有 Go 模块，自动展开 ~ 与工作区相对路径）
    - id=netrc,src=~/.netrc
  ssh:                              # 可选：BuildKit --ssh（透传本机 SSH Agent 或指定私钥）
    - default
```

单个服务或网关可通过 `services.<alias>.image` / `gateway.image` 覆盖 `name`、`tag`、`dockerfile`、`platforms`、`builderImage`、`runtimeImage`、`alpineMirror`、`buildArgs`、`secrets`（按 `id` 合并覆盖）与 `ssh`（按 `id` 合并覆盖）。配置 `secrets` / `ssh` 或传入 `--secret` / `--ssh` 时，CLI 会自动使用 `docker buildx build`（单架构附带 `--load`，并注入 `DOCKER_BUILDKIT=1`），构建镜像中零密钥残留。未显式指定 `gateway.image.dockerfile` 且根目录暂无 `Dockerfile` 时，CLI 会自动回退到旧版网关的 `deploy/docker/gateway.Dockerfile` 并同时注入 `GO_IMAGE` 与 `BUILDER_IMAGE`。

```sh
# 构建工作区全部服务（若网关已检出且包含 Dockerfile，也会自动纳入）
goairix stack build

# 仅构建指定一个或多个目标（支持服务别名与 gateway）
goairix stack build gateway user order

# 临时切换多架构并推送到仓库（或 --output ./dist 导出 OCI tar 包）
goairix stack build user --platform linux/amd64,linux/arm64 --tag v1.3.0 --push

# 仅预览最终执行计划（不调用 docker）
goairix stack build --dry-run --json
```

**构建参数优先级（从低到高）**：工作区 `image` 基础镜像字段 → 工作区 `image.buildArgs` → 服务/网关 `image` 基础镜像字段 → 服务/网关 `image.buildArgs` → 命令行 `--builder-image` / `--runtime-image` / `--alpine-mirror` → 命令行 `--build-arg`。工作区 `goProxy`（或宿主机 `GOPROXY`）会在未显式传 `--build-arg GOPROXY=...` 时自动透传。

## IDE 断点调试与日常排查

想在 GoLand / VS Code 中对工作区内的 `order` 服务直接打断点调试，同时让 `gateway` 和 `user` 照常运行：

```sh
# 1. 一键生成 IDE 调试配置（.run/ 与 .vscode/launch.json 已自动加入工作区 .gitignore）
#    加 --open 可直接用 GoLand / VS Code 打开整个工作区
goairix stack ide goland --open
# 或：goairix stack ide vscode --open

# 2. 启动除 order 之外的全部服务与网关（order 的端口和网关路由仍会自动就绪）
goairix stack up --exclude order
```

随后在 IDE 右上角直接选择生成的 `goairix-order` 配置点击 Debug 即可。如果需要在其他工具中手动配置，可运行 `goairix stack env order [--format json|env|shell]` 获取完整的 `-config` 参数和环境变量。IDE 启动后，`goairix stack status` 会将其识别为 `external/IDE`（外部/IDE 运行中），发往网关的请求会直接命中 IDE 断点。
