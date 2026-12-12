# Goairix CLI 使用手册

从零开始可以先创建一个 HTTP 服务，再为它添加组件和业务模块。需要在本机联调多个服务时，新建一个独立的 stack 目录，集中管理网关、配置、服务发现和 Docker Compose 部署。

[安装与命令速查](#安装与命令速查) · [命令补全](#命令补全) · [创建服务](#创建服务) · [选择和追加组件](#选择和追加组件) · [添加业务模块](#添加业务模块) · [部署多个服务](#部署多个服务) · [接入已有基础设施](#接入已有基础设施) · [日常操作与排查](#日常操作与排查)

## 安装与命令速查

生成服务需要 macOS、Linux 或 Windows x64、Git，以及能下载 Go 模块和生成工具的网络或缓存。服务模板要求 Go 1.26.11 或更高版本。启动 stack 还需要运行中的 Docker 和支持现代 Compose Specification 的 `docker compose` 插件。单独创建、开发或测试 HTTP 服务时可以直接使用 Go。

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
| 任意已有目录 | `goairix skill install [--dir <path>]` | 安装项目级 AI 技能，默认写入当前目录 |
| 服务的父目录 | `goairix new <name> --go-module <path> [--components <list>] [--dry-run]` | 创建一个独立服务 |
| 服务根目录 | `goairix add <component...> [--dry-run]` | 追加一个或多个组件 |
| 服务根目录 | `goairix module add <name> [--dry-run]` | 创建一个业务模块 |
| stack 的父目录 | `goairix stack init <name> [--go-module-prefix <prefix>]` | 创建部署清单 |
| stack 根目录 | `goairix stack service add <path> [--as <alias>] [--dry-run]` | 登记已有服务，可用 `--repo` 与 `--branch` 记录源码来源 |
| stack 根目录 | `goairix stack service new <name> [--go-module <path>] [--components <list>] [--dir <path>] [--dry-run]` | 生成服务并登记，可用 `--repo` 与 `--branch` 记录源码来源 |
| stack 根目录 | `goairix stack plan [--json]` | 离线检查清单并查看部署计划 |
| stack 根目录 | `goairix stack up [--bootstrap]`、`goairix stack status [--json]`、`goairix stack down` | 启动、检查和停止部署 |
| stack 根目录 | `goairix stack dev <alias>` | 按需构建并重载一个已部署的开发服务 |
| stack 根目录 | `goairix stack logs <target> [-f\|--follow] [--tail <n>] [--since <duration>] [--timestamps]` | 查看业务服务、托管网关或托管 etcd 容器日志 |
| stack 根目录 | `goairix stack config render <目标> --out <新文件>` | 离线导出按当前清单装配的完整配置 |
| stack 根目录 | `goairix stack config get <目标> [--out <文件>] [--force]` | 从 etcd 读取业务服务或网关的当前远端配置 |
| stack 根目录 | `goairix stack config diff <目标> --file <yaml>` | 校验本地配置并预览与 etcd 远端文档的脱敏差异 |
| stack 根目录 | `goairix stack config publish <目标> --file <yaml>` | 将完整配置发布到业务服务或托管网关绑定的 etcd key |

交互模式按回车接受方括号中的默认值，可用退格键修改输入，按 Ctrl+C 退出向导。自动化脚本使用完整参数。表中 `[ ]` 表示可选参数，执行时省略方括号。

### 在 Windows PowerShell 中运行

在本地 NTFS 工作目录使用 Go 1.26.11 或更高版本及 Git for Windows。确保 PowerShell 能找到 `git.exe` 和 `go.exe`。CLI 会调用 Git 自带的 shell 运行模板生成器。

在 GitHub Releases 选择要安装的版本，将该版本的 `goairix-windows-amd64.exe` 和 `SHA256SUMS` 下载到同一目录，在该目录打开 PowerShell，校验文件并查看版本。[GitHub Releases](https://github.com/goairix/cli/releases)

```powershell
$file = 'goairix-windows-amd64.exe'
$hash = (Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash.ToLowerInvariant()
if ((Get-Content -LiteralPath .\SHA256SUMS) -notcontains "$hash  $file") {
    throw 'Windows 可执行文件的 SHA-256 与发布清单不符'
}
.\goairix-windows-amd64.exe version
```

确认 CLI 和模板版本都与所选发布标签一致（例如 `v0.10.0`）。将校验过的文件改名为 `goairix.exe` 并放入 `PATH` 中的目录，然后到准备存放服务源码的目录运行：

```powershell
goairix new greeter --go-module example.com/team/greeter --components http
Set-Location greeter
$env:GOWORK = 'off'
go run .
```

在另一个 PowerShell 窗口执行 `Invoke-RestMethod 'http://127.0.0.1:8080/v1/hello?name=Windows'`。维护已有项目时，可从项目目录运行 `goairix add health` 和 `goairix module add orders`。

`goairix new` 会为新项目安装 Git 钩子。重新克隆带有该安装脚本的项目后，在项目根目录运行 `.\scripts\install-hooks.cmd` 即可重新安装，PowerShell 和 CMD 均可使用。

旧项目若在检出后提示 shell 脚本含有 `\r`，在项目的 `.gitattributes` 中为 `*.sh` 和 `scripts/hooks/*` 设置 `text eol=lf`，将对应脚本保存为 LF 后再运行。

Windows x64 上运行 Stack 时，将 Docker Desktop 切换为 Linux 容器模式。Windows 11 上已实测服务部署、HTTP 访问、按需重载和故障恢复。[Windows 验证范围](windows-support.md)

### 选择 stack 的 Go 工具链

交互运行 `goairix stack service new` 时，CLI 列出本机满足最低版本的 Go SDK，显示版本和安装路径。输入对应编号即可使用该版本。生成工具、Wire 和最终构建都使用所选 SDK，终端默认的 Go 版本保持原样。

直接回车或输入 `0`、没有合适的本机版本，或使用非交互命令时，CLI 使用 stack 私有的 SDK。内置下载支持 macOS 和 Linux 的 amd64、arm64，以及 Windows x64。首次从 Go 官方下载最低版本，校验后安装到 `goairix.stack.yaml` 同级的 `.go/go1.26.11.<系统>-<架构>/`。同一 stack 后续创建服务时会校验并复用这份 SDK。`.go/` 由 Git 忽略，`--dry-run` 可以离线预览。

`stack service new` 还会将本次选用的本机或 stack 私有 SDK 路径写入服务根目录被 Git 忽略的 `.goairix.local.mk`。后续在服务根目录执行 `make test`、`make init` 等命令时，`Makefile` 按“命令行 `GO`/`GO_ROOT` 覆盖 → `.goairix.local.mk` → `../.go/` 私有 SDK → `GOTOOLCHAIN=auto`”的优先级自动选用对应 Go 版本，不会修改终端默认的 Go 配置。

如果需要代理，在 stack 根目录只为本次命令传入代理地址。下面的端口按本机代理调整。

```sh
HTTPS_PROXY=http://127.0.0.1:7890 goairix --lang=zh stack service new passport \
  --go-module example.com/team/passport --components http,grpc-server
```

### 命令补全

**zsh** 用户在当前终端执行下面两行即可启用。将它们放进 `~/.zshrc` 可在新终端自动启用。使用 Oh My Zsh 等已初始化补全的框架时，把第二行放在框架加载之后即可。

```zsh
(( $+functions[compdef] )) || { autoload -Uz compinit && compinit; }
source <(goairix completion zsh)
```

**Bash** 用户在当前终端执行下面两行，持久启用时放进 `~/.bashrc`。在 macOS 上使用 Bash 登录 shell 时，请确认 `~/.bash_profile` 会加载 `~/.bashrc`。第一行启用 Goairix 补全，第二行让 Readline 在有多个候选时按一次 Tab 就列出全部候选，对当前 Bash 会话中的其它命令也生效。

```bash
eval "$(goairix completion bash)"
bind 'set show-all-if-ambiguous on'
```

**PowerShell** 用户在当前终端执行下面一行即可启用，持久启用时写入 `$PROFILE`：

```powershell
goairix completion powershell | Out-String | Invoke-Expression
```

输入完整命令后留一个空格，再按 **Tab**。例如，`goairix stack ` 会列出 `config`、`dev`、`down`、`help`、`init`、`plan`、`service`、`status` 和 `up`，继续输入 `goairix stack service ` 会列出 `add` 和 `new`。只有一个匹配项时，Tab 会直接补齐。

- `goairix new user --go-` 可补全为 `--go-module`。在 `--components http,gr` 后按 Tab，只补全逗号后的组件名。
- 在 stack 根目录输入 `goairix stack dev `，可补全清单中的服务别名和托管的 `gateway`。`stack config render` 可补全业务服务和托管网关，`stack config publish` 可补全绑定了 etcd 配置键的目标。
- `stack service add` 和 `--dir` 补全本地目录，`stack config publish <别名> --file` 补全本地文件路径，`stack config render <别名> --out` 补全输出路径。上述操作均可离线使用。

### 让 AI agent 使用 CLI

`goairix new`、`goairix stack init` 和 `goairix stack service new` 都会把技能安装到新项目根目录的 `.agents/skills/goairix-cli/SKILL.md`。stack 和其中的服务各有一份，可以分别提交到各自的仓库。[查看技能内容](../skills/goairix-cli/SKILL.md)

在已有目录中可以单独安装，目录中无需有 Goairix 清单，也无需联网。通过 `stack service add` 登记已有服务时，CLI 保留服务仓库原样。要给该服务补装技能，可在 stack 根目录指定服务路径。

```sh
goairix skill install
goairix skill install --dir ./catalog
```

省略 `--dir` 时使用当前目录。脚本显式传入空目录值时，命令会报错并停止写入。重复执行时，内容相同会直接成功。如果项目已有同名技能且内容不同，CLI 会提示冲突并保留原文件。

### 中文提示

`--lang=zh` 只对本次命令生效，可放在子命令前或末尾。也可设置环境变量 `GOAIRIX_LANG=zh`（或 `en`）作为默认语言，命令行传入 `--lang` 会覆盖环境变量。省略两者时使用英文。

```sh
goairix --lang=zh new greeter
goairix stack init shop --lang=zh
```

确认问题支持输入“是”“否”或 `yes`、`no`，回车接受默认值。组件名、路径和写入清单的选项使用原值。例如，接入已有 etcd 时输入 `external`。子命令的 `--help`、输入校验、`stack status` 的状态摘要和配置发布预览会使用中文。Docker 返回的状态码和外部工具的原始诊断仍可用于排查。

## 创建服务

在存放项目的父目录运行以下命令。将 `example.com/team/greeter` 换成自己的 Go module 路径，它也会用于生成代码的 import。目标目录必须尚未存在。

```sh
goairix new greeter --go-module example.com/team/greeter --components http --dry-run
goairix new greeter --go-module example.com/team/greeter --components http
cd greeter
GOWORK=off go run .
```

在另一个终端请求 `curl -sS 'http://127.0.0.1:8080/v1/hello?name=Goairix'`。成功时业务码为 `200`，问候语为 `Hello, Goairix!`。响应的顶层 `trace_id` 会延续有效的 W3C `traceparent`，没有有效上游上下文时会生成新 ID。关闭链路上报后仍可通过该 ID 关联本地日志。

`new` 初始化 Git 的 `main` 分支并设置项目钩子。提交时带上 `.goairix.yaml`，其中记录了已选组件和模板锁。后续 `add` 和 `module add` 都会读取这份文件。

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

服务默认读取当前目录的 `configs/config.yaml`，可用 `go run . -config <路径>` 指定配置文件。单项配置也可以通过 `.env` 或进程环境变量覆盖，可用名称见该服务的 `.env.example`。例如端口被占用时，执行 `SERVER_HTTP_PORT=18080 GOWORK=off go run .`，再将请求地址改为端口 `18080`。

## 选择和追加组件

`goairix new` 和 `goairix stack service new` 默认使用 `base`，包含 `http` 和 `health`。脚本可以省略 `--components`，交互向导在组件提示处按回车即可。显式传入的列表决定本次选择，例如 `--components=http` 只选 HTTP，`--components=base,redis` 在基础组合上增加 Redis，`--components=full` 则一次选中全部组件（与 `goairix/app` 的全量基础设施与协议布局一致）。每个项目至少选择一个运行入口，包括 `http`、`grpc-server`、`websocket`、`health` 或 `mq`。

| 组件 | 何时选择 |
| --- | --- |
| `http`、`websocket`、`health` | 提供 HTTP API、WebSocket 服务或独立健康监听，可分别选择 |
| `grpc-server`、`grpc-client` | 对外提供 gRPC 方法或调用下游。`grpc` 是同时选择两者的简写 |
| `gateway` | 让服务的 HTTP 实例接入网关，自动包含 `http`。网关进程可由 stack 单独管理 |
| `registry` | 启用 gRPC 实例注册或发现，需同时选择 `grpc-server` 或 `grpc-client` |
| `database`、`redis`、`storage` | 使用数据库、Redis 缓存或文件存储。连接参数在服务配置中填写 |
| `mq` | 发布和消费消息。用内存驱动可在单进程内验证 Hello 事件 |
| `config-center`、`observability` | 从静态文件或 etcd 加载配置，或通过 OpenTelemetry 上报日志、指标和链路 |
| `full` | 简写别名，一次选中全部组件，生成与 `goairix/app` 一致的全量基础设施与协议服务 |

组件选择决定生成哪些代码和依赖。监听和注册由运行配置决定。例如 `server.http.enabled` 控制 HTTP 监听，`gateway.enabled` 控制 HTTP 实例接入网关，两者可独立配置。服务端还可以开启 `server.grpc.enabled` 并设置 `etcd.grpc.enabled=false`，供固定地址的 gRPC 客户端直连。

### 给已经改过的项目添加组件

在含有 `.goairix.yaml` 的服务根目录执行。这里多个组件名以空格分隔，例如 `goairix add redis health --dry-run`。只添加健康监听可以按下面两步操作。

```sh
goairix add health --dry-run
goairix add health
```

预览会列出拟写入的路径、可能重新生成的文件和新增配置键。正式追加时，CLI 在副本中合并模板、生成代码并验证，然后将结果写回。已安装的组件可以重复指定。如果冲突涉及业务代码，按输出的路径检查本地改动，再重新预览。项目 README 已被改写或删除时，CLI 保留本地处理，并在需要时提示补充说明。

例如，已经替换了 Hello 仓储的项目再追加 `redis` 时，CLI 会保留自定义的 Wire 绑定，并提示接入位置。由业务代码决定给哪个仓储加缓存。使用 Redis 持久化本地分片上传状态时，默认 key 前缀为 `fs:multipart:`。线上服务若自行更改前缀，应先完成在途上传或迁移对应状态。

升级 CLI 后，旧项目继续使用 `.goairix.yaml` 锁定的模板。CLI 按需从对应 GitHub Release 下载 `goairix-templates.zip`，校验摘要和模板元数据并缓存。没有项目记录的服务不支持就地追加。开发工具使用独立缓存，可通过 `GOAIRIX_TOOL_CACHE` 指定位置。

## 添加业务模块

在服务根目录创建 `user` 模块。模块名以小写字母开头，后续可用小写字母和数字。为模块选择尚未使用的 Go 包名。

```sh
goairix module add user --dry-run
goairix module add user
```

以 HTTP 项目为例，生成的文件分别承接一次请求的不同阶段。

| 路径 | 职责 |
| --- | --- |
| `internal/interfaces/http/handler/user/`、`internal/interfaces/http/dto/{request,response}/user/` | 接收请求、转换参数并返回响应 |
| `internal/application/user/service/`、`internal/application/user/dto/` | 编排用例，定义应用层命令与结果 |
| `internal/domain/user/model/`、`internal/domain/user/service/` | 定义业务模型与领域行为 |
| `internal/di/modules/user.go` | 提供 `UserModuleSet`，供 Wire 组装依赖 |

已选的入站组件决定生成的适配器。gRPC 服务端生成服务骨架，WebSocket 生成处理器，MQ 的事件处理器位于 `internal/application/user/event/handler/`。CLI 在写入前检查同名目录、文件和声明。已有业务入口和路由表由项目维护。

要让新用例对外可用，先实现领域行为及应用方法，再将 `modules.UserModuleSet` 加入 `internal/di/module.go` 的 `ModulesSet`，让对应入口依赖新处理器，注册实际的路由、RPC 方法或消息订阅，最后执行 `make wire` 和 `make test`。历史项目的目录布局以自己的模板锁和预览结果为准。

## 部署多个服务

下面以已有的 `greeter` 和新建的 `catalog` 为例。网关把 HTTP 请求转给两个服务，gRPC 客户端直接连接目标服务。一个三成员 etcd 集群承担远程配置和 gRPC 注册，网关从文件加载完整配置，使用静态上游。

### 初始化 stack 和托管后端

回到 `greeter/` 的父目录，创建与它同级的 `shop-dev/`。下面用非交互模式生成最小清单，方便直接使用给出的配置。在终端省略 `</dev/null` 即可使用配置向导。

```sh
goairix stack init shop-dev --go-module-prefix example.com/team </dev/null
cd shop-dev
```

Go 模块前缀也可以在交互向导中填写，或在已有清单的顶层设置 `goModulePrefix`。末尾的 `/` 可省略。设置后，新建的 `catalog` 服务默认使用 `example.com/team/catalog`。单个服务可用 `--go-module` 指定完整模块名。省略前缀的 stack 会在交互时询问模块名，脚本需传入 `--go-module`。

将以下内容写入刚生成的 `goairix.stack.yaml`。这是一份添加服务前的完整清单。网关监听本机的 `18080`，后端名 `shared` 可被多个组件引用。单成员开发环境在首次部署前将 `members` 设为 `1`。

```yaml
schemaVersion: 1
name: shop-dev
goModulePrefix: example.com/team
backends:
  shared:
    driver: etcd
    mode: managed
    members: 3
configCenter:
  backend: shared
  keyPrefix: /shop/config
registry:
  grpc:
    backend: shared
    prefix: /shop/grpc
gateway:
  mode: managed
  listen: "127.0.0.1:18080"
  configFrom: {type: file}
  discovery: static
```

### 从项目仓库运行托管网关

选择 `managed` 后，`stack init` 会询问网关源码目录和 Git 仓库。默认在 `goairix.stack.yaml` 同级的 `gateway/` 中检出官方 v0.4.0。团队维护独立网关时，填写项目仓库和开发分支，例如：

```yaml
gateway:
  mode: managed
  path: ./gateway
  repo: git@github.com:your-team/shop-gateway.git
  branch: dev
  listen: "127.0.0.1:18080"
  configFrom: {type: file}
  discovery: static
```

`goairix stack plan` 可离线查看源码位置。首次 `stack up` 克隆缺失的仓库，使用工作目录中的 `deploy/docker/gateway.Dockerfile` 构建，向容器的 `8080` 端口转发流量。网关使用独立的 Git 仓库，自动克隆的目录会加入 stack 的 `.gitignore`。已有目录始终使用当前分支及本地修改；需要同步或切换分支时，在网关仓库中执行 Git 命令。

托管和外部网关都用 `gateway.configFrom` 指定**整份 `gateway.yaml` 的来源**。旧清单中的 `routesFrom` 仍可读取，键值和路径沿用原配置。迁移时把字段名换成 `configFrom`，一份清单只能用其中一种拼法。如果外部网关原来提供的文件或 etcd 值只有 `routes`，请让维护者提供当前运行的完整配置。

项目可以在 `cmd/gateway` 中装配自己的中间件，并在仓库根目录的 `gateway.yaml` 中维护鉴权、超时、日志等策略。stack 根据清单注入监听地址、发现后端和服务绑定。同一前缀、上游服务和 `strip_prefix` 匹配时保留项目定义的路由策略；同名或同前缀的路由目标、前缀或剥离规则冲突时，部署会报错。项目路由覆盖某个前缀时，若 stack 要在其下添加更具体的路由，需在 `gateway.yaml` 中显式声明该子路由及其鉴权策略。匹配方式与网关一致，按最长字面前缀匹配。文件模式将装配后的整份配置挂载给网关。要把托管网关的配置交给 etcd，在现有的 `gateway` 段中设置：

```yaml
  configFrom:
    type: etcd
    backend: shared
    key: /shop/dev/config/gateway.yaml
```

`stack up` 首次向该 key 写入完整的网关文档，包含项目设置的 `server.route_prefix`、鉴权、路由及 stack 装配的服务发现配置。网关通过 Compose 环境变量连接该 key。之后可在 etcd 中修改网关配置，重复 `up` 会保留已发布的值。外部网关的配置由其维护者发布。

修改清单中的路由后，还要同步更新这个 key 中的 `routes`。例如将 `/passport` 改为 `/accounts` 时，在 etcd 中保留该路由原有的鉴权配置，并核对 `prefix`、`service` 和 `strip_prefix`。使用静态发现时，若服务的**容器内 HTTP 端口**变化，还要更新 `discovery.static.services.<服务名>` 中的容器别名和端口。单独修改宿主机的 `http.publish` 无需调整网关上游。再次运行 `stack up` 时，CLI 会检查这些绑定；遇到冲突会指出 key 和字段，并在替换网关或业务容器前停止。

旧清单首次本地检出沿用原先锁定的官方提交。如果已有业务服务占用 `gateway/`，在清单中设置 `gateway.path: ./edge`（或其它空闲目录），再执行 `goairix stack up`。官方 v0.3.0 示例配置沿用旧 stack 的默认路由，修改注释、键顺序或换行符不会启用示例路由和鉴权方案。项目定制网关时，请在自己的 `gateway.yaml` 中只保留实际使用的路由和鉴权方案。

托管网关的本地入口为只读挂载的 `/etc/gateway/gateway.yaml`。etcd 模式下，这个文件仅供配置加载器引导连接。构建上下文排除仓库根目录的 `gateway.yaml`，CLI 会从构建副本中移除官方 Dockerfile 里复制示例配置的指令。自定义 Dockerfile 时，镜像构建步骤应只依赖源码和构建资源。

### 添加已有服务和创建新服务

在 `shop-dev/` 运行下面的命令。终端会显示建议的绑定，此例在 `Customize these bindings?` 处按回车。自动化脚本从非交互输入运行时会采用相同的默认值。

```sh
goairix stack service add ../greeter --as greeter --dry-run
goairix stack service add ../greeter --as greeter
goairix stack service new catalog \
  --components http,grpc-server,registry,config-center
goairix stack plan
```

- `service add` 读取已有服务的 `.goairix.yaml`、Go module 和配置，将绑定写入 stack 清单。服务源码和 Git 仓库保留原样。省略 `--as` 时使用服务项目记录的名称。另一个 stack 下的独立服务也能按路径接入，两个 stack 各自保存部署绑定。
- `service new` 默认在 `goairix.stack.yaml` 所在目录创建服务。本例生成 `shop-dev/catalog/`，清单记录 `path: catalog`。服务有自己的 Git 仓库，CLI 会将服务目录加入 stack 根目录的 `.gitignore`。使用 `--dir` 可指定其他尚未存在的目标目录，使用 `--dry-run` 可预览实际路径和组件绑定。
- 已登记的 `../greeter` 等路径仍按清单解析。创建中断后，用相同的目标目录重试。如果中断的是 v0.4.1 或更早版本在上级目录创建的服务，重试时显式传入原路径，例如 `--dir ../catalog`。
- 本例中两个服务的 HTTP 路由分别为 `/api/greeter` 和 `/api/catalog`，默认转发时剥离前缀。只有 `catalog` 选择了 `config-center` 和 gRPC 注册所需组件，因此它会绑定 `/shop/config/catalog`，并向 `/shop/grpc` 前缀注册实例。
- 已登记服务再次 `add` 会沿用保存的绑定。修改其配置 key、对外端口或路由前缀时，编辑 stack 清单中的 `services.<别名>`，再运行 `goairix stack plan`。

**业务 HTTP 默认只在容器网络内监听。** 托管网关通过容器网络访问上游，服务可以只配置 `http.route`。网关的宿主机入口由 `gateway.listen` 单独指定。

本机调试需要直连服务时，在 `services.<别名>.http` 下添加 `publish: "127.0.0.1:8081"`，再运行 `goairix stack up`。宿主机的 `8081` 会转发到服务配置中的 HTTP 端口。删除 `publish` 并再次运行 `up` 即可收回直连入口，已有网关路由继续工作。用 `goairix stack plan` 可以核对容器端口和宿主机映射。

### 从独立仓库克隆缺失的开发服务

团队可以只检出部署仓库，在 stack 根目录执行 `goairix stack up`。为需要自动克隆的服务同时填写仓库地址和分支。例如，在 `dao/goairix.stack.yaml` 中这样登记 `passport`，首次启动时会将远端 `dev` 分支检出到 `dao/passport/`。

```yaml
services:
  passport:
    path: passport
    repo: git@github.com:your-team/passport.git
    branch: dev
```

也可以在登记或新建时传入 `--repo <地址> --branch <分支>`。已有登记可以直接编辑清单。新服务需先将代码推送到指定仓库的分支，其他开发者才能克隆。私有仓库使用本机 Git 的 SSH 或 HTTPS 身份凭据。

`stack plan` 离线列出待克隆的服务。`stack up` 处理缺失的目录，检查检出的源码和绑定后再部署。已有目录沿用本地分支和未提交的修改，更新代码由开发者在服务仓库执行。自动克隆写入 stack 内的相对路径，并在 stack 仓库中忽略服务目录。`../greeter` 等外部路径需要每台开发机自行检出。`.agents/` 是 stack 的 AI 技能目录，服务源码请使用独立子目录，例如 `./catalog`。服务的源码分支记录在清单中，镜像锁文件仍管理镜像和构建输入。

### 启动、发布配置和重启

```sh
goairix stack up --bootstrap
goairix stack status
curl -sS 'http://127.0.0.1:18080/api/catalog/v1/hello?name=Goairix'
```

清空 Docker Desktop 后，如果要把当前引擎当作新的开发环境，在原 stack 目录执行 `goairix stack up --bootstrap`。这也适用于引擎 ID 没变、但原来的容器和托管 etcd 卷都已清空的情况。CLI 核对资源后重新初始化集群，沿用服务源码、镜像锁和本地管理端数据。新 etcd 的配置来自当前项目文件，只保存在旧 etcd 中的修改需要从备份恢复。普通 `stack up` 继续检查原引擎和卷的身份。部分卷丢失时应恢复原卷；容器已停但卷完整时直接 `stack up` 即可。

首次分配托管 etcd 卷时需要 `--bootstrap`。为服务绑定 `configKey` 后，`stack up` 会读取服务的 `configs/config.yaml`（可由 `configFile` 指定），合并可选的 `seedFile` 初始覆盖项，再应用 stack 的监听、注册和发现设置。CLI 在启动服务前把这份完整 YAML 写入缺失的 key。

在终端运行 `goairix stack up --lang=zh` 可以看到当前正在为哪些服务构建镜像、正在启动或复用哪个容器，以及正在等待哪个服务就绪。`goairix stack down --lang=zh` 会逐项显示正在停止的容器和正在移除的网络。两条命令都在成功后显示完成提示。标准输出重定向到文件或管道时保持静默，脚本可通过退出码判断结果，错误仍写入标准错误。

容器从 Compose 的 `CONFIG_CENTER_TYPE=etcd`、`CONFIG_CENTER_ETCD_ENDPOINTS` 和 `CONFIG_CENTER_ETCD_KEY` 获取连接信息。加载器仍需打开一个本地 YAML，里面只保留可选的 etcd 连接参数。使用静态配置的服务继续从本地挂载加载完整配置。

首次发布后，业务配置以 etcd 中的文档为准。例如要修改 Hello 的 `hello.max_name_runes`，可在 etcd-manager 中编辑该字段，也可以将当前完整文档导出到 `local/catalog.yaml`，修改后执行：

```sh
goairix stack config publish catalog --file local/catalog.yaml
```

### 离线查看配置和修复启动失败

在 stack 根目录运行 `stack plan`，查看清单指定的文件或 etcd key，以及网关发现上游的方式。`stack status` 可核对当前容器启动时实际指定的来源。注册发现使用 etcd 的网关也可以从文件读取配置；看到注册记录不能据此确定网关配置已发布或应用已热加载。

使用 etcd 时，支持采纳回执的服务和托管网关会报告进程已观察和已采纳的修订号。`stack status` 使用读取凭据查询同一集群、同一键的当前修订号，显示已采纳最新版本、待采纳、更新被拒绝、需要重启或回退到本地配置。读取 etcd 失败时，仍会显示进程报告的修订号。容器内的主进程（PID 1）负责写入回执。旧版程序、由进程管理器启动的子进程，以及只有上次启动回执的容器，仅显示启动时指定的 etcd 键。

新建项目从 CLI v0.7.0 的模板获得回执支持。升级已有项目时，网关源码可更新到 `v0.4.0`。业务服务需要将 `github.com/goairix/config` 和 `github.com/goairix/config/source/etcd` 更新到 `v0.2.0`，在监听和服务注册就绪后调用 `WatchApplied`。热更新回调在应用成功后返回，遇到需要重启的字段时返回字段名，拒绝更新时返回错误。完成源码升级后，在 stack 根目录运行 `goairix stack up` 重新构建容器，再运行 `goairix stack status --lang=zh` 核对。已有网关目录会使用当前检出的源码，缺失目录会按原锁文件恢复。

在终端运行 `goairix stack status` 后，会先显示查询提示，再按固定顺序逐段输出项目、容器、监听端口和注册情况。独立的探测最多同时执行四项。外部 etcd 或网关响应较慢时，可以先查看已经输出的结果，按 Ctrl+C 可取消剩余检查。输出重定向到文件或管道时只包含状态报告。

目标可填写业务服务别名，托管网关使用 `gateway`。`render` 会校验完整 stack 清单，再按目标装配 YAML。渲染业务服务只需检出该服务。渲染托管网关需要检出网关及所有配置了 `http.route` 的服务，以确定上游服务名和监听端口。请指定一个父目录已存在的新文件。输出权限为 `0600`，适合放在已被 Git 忽略的 `local/` 目录。

```sh
mkdir -p local
goairix stack config get catalog --out local/catalog.yaml
goairix stack config diff catalog --file local/catalog.yaml
goairix stack config render catalog --out local/catalog.base.yaml
goairix stack config render gateway --out local/gateway.base.yaml
```

`get` 直接从 etcd 拉取当前远端文档（省略 `--out` 输出到标准输出，覆盖已有文件需加 `--force`）。`diff` 校验本地文档完整性并预览与远端文档的脱敏差异，不写入 etcd。

如果启动提示服务配置缺少 `app.name`，或提示网关配置不完整，先运行 `goairix stack status` 找到 etcd-manager 地址。在管理页面查看报错 key 的现有值，把需要保留的远程修改合入刚生成的 YAML，再发布对应目标并重试启动。修复托管网关时可以运行以下两条命令。

```sh
goairix stack config publish gateway --file local/gateway.base.yaml
goairix stack up
```

`render` 读取本地输入。远端的业务值、鉴权策略或凭据可能已经单独更新，发布前请核对合并结果。文件模式可直接渲染，`publish` 需要目标绑定 etcd key。外部网关的配置由维护者发布。

`stack up` 和 `publish` 都会对照该服务本地配置与 `seedFile` 装配出的字段。远程文档可以修改业务值、增添字段或调整列表内容。服务配置需保留项目声明的顶层配置段和 `app.name`。段内可以省略使用应用默认值的选项，已填写的映射和列表需保持对应结构。例如，本地有 `hello.max_name_runes` 时，只提交一份含 `app.name` 的 YAML 会在预览前报错。

`publish` 预览目标集群、key 和修订号，再用整份文件替换当前文档。若期间发生并发修改，先核对最新值，再重新发布。

从 v0.6.2 升级时先运行 `goairix stack up`。托管 etcd 中由旧 CLI 创建且从未修改的 `{}` 和仅含路由的网关初始文档会自动补全。手工修改过的旧配置保留原值；如果它只含局部覆盖项，请将这些修改合入完整文档后发布。曾由 stack 初始化、随后被手动删除的托管 key 需要显式恢复。

```sh
goairix stack down
goairix stack up
goairix stack status
```

`down` 保留托管数据卷。日常重启使用 `up` 复用原集群。遇到成员数、集群身份或卷不一致时，应恢复原配置和卷后重试。部署文件分为三类。

| 路径 | 如何管理 |
| --- | --- |
| `goairix.stack.yaml`、`goairix.stack.lock` | 前者保存部署意图，后者在部署时锁定镜像及构建输入。两者都适合提交 |
| `.goairix/` | 本机生成的 Compose 配置、资源归属和运行记录，保留以便重启和停止 |
| `local/` | 本机 env 文件、证书及业务配置等。与 `.goairix/` 一起由 stack 的 `.gitignore` 忽略 |

服务的 `envFile` 在容器启动时加载。如果文件位于某个服务的源码目录，CLI 会按文件路径将它排除在该服务的 Docker 构建上下文之外，即使引用它的是另一个服务。

### 打开托管 etcd 的管理页面

每个 `mode: managed` 的 etcd 后端自带一个 [etcd-manager v0.1.0](https://github.com/goairix/etcd-manager/tree/v0.1.0) 管理页面。配置中心与注册发现共用同一后端时，从同一个页面查看。分别绑定不同后端时，每个页面只连接对应集群。已有托管集群执行 `goairix stack up` 即可接入管理端。外部 etcd 继续使用其原有的管理入口。

```sh
goairix stack status
# 打开 etcd-manager <后端名> 所显示的 http://127.0.0.1:<端口>
# 以 shared 后端为例，使用 admin 登录，初始密码从本机读取
cat .goairix/manager-shared/admin-password
```

首次启动时 CLI 从锁定提交构建上游前后端镜像，并在隔离容器中设置随机管理员密码。只有 Web 页面发布到本机回环地址。重新创建容器后端口可能改变，可用 `stack status` 查询。

管理端按本后端实际绑定的 `configCenter.keyPrefix`、`registry.http.prefix` 和 `registry.grpc.prefix` 创建环境。例如前缀分别为 `/dao/dev/config/`、`/dao/dev/gw-services/` 和 `/dao/dev/grpc-services/` 时，公共根为 `/dao/dev/`。网关完整配置的来源由 `gateway.configFrom` 指定。选择 etcd 时可在对应集群的 KV 页面按该配置键查看完整 YAML。只有集群而没有这些绑定时，直接使用集群状态和 KV 页面。相对路径和绝对路径无法共用一个根时，CLI 分别创建环境。v0.1.0 的 HTTP 服务页面无法表示 `gw-services/` 这样的单段相对前缀，此类键可在 KV 页面查看。

`stack up` 确认托管集群身份后，先启动管理端并通过 Web 入口检查 API，再校验和初始化网关及服务配置。后续配置校验失败时，管理端仍可用于查看和修复原值。首次启动在这一步成功前中断，如果重试时修改了前缀，CLI 会按新前缀重新初始化，并将上次尝试的数据库和凭据一起保存在 `.goairix/manager-<后端名>.unconfirmed-*`。

首次启动成功后，可在页面修改前缀、环境名称和账号密码。`down` 后再 `up` 会复用管理端的 SQLite 数据库和 JWT 密钥。备份时同时保留 etcd 数据卷和整个 `.goairix/manager-<后端名>/` 私有目录，后者包含账号、审计记录和密钥。

### 按需构建和重载一个服务

在已运行的 stack 中开发时，可以先让开发者或 AI Agent 连续修改多个文件。保存文件不会触发部署。一批改动完成后，从 `goairix.stack.yaml` 所在目录运行一次命令，例如更新已登记为 `catalog` 的服务：

```sh
goairix stack dev catalog
```

重载使用当前工作区的代码（含未提交的修改）及绑定的 `envFile`，沿用已部署的端口和网络。只重载选中的服务，输入相同时复用运行中的容器。

从旧版 CLI 升级后，首次 `stack up` 或 `stack dev` 会按新的镜像比对方式重建相应的本地构建容器。后续构建若仅更新了 BuildKit 的构建证明，运行中的服务会继续复用。

| 改了什么 | 怎样生效 |
| --- | --- |
| 业务服务的 Go 代码 | 运行 `goairix stack dev catalog` |
| 使用本地配置的服务 | 修改 `configs/config.yaml`（或 `configFile` 指定的文件）后，运行 `goairix stack dev catalog` |
| 使用 etcd 的服务 | 在 `services.catalog.configKey` 对应的完整文档中修改业务字段。可在 etcd-manager 中编辑，或用 `goairix stack config publish catalog --file local/catalog.yaml` 发布整份文档。重载进程仍会读取同一个远程 key |
| 托管网关的源码或文件配置 | 修改 Go 代码后运行 `goairix stack dev gateway`。使用 `configFrom.type: file` 时，编辑项目中的 `gateway.yaml` 后也运行该命令 |
| 使用 etcd 的托管网关 | 首次初始化后，路由、全局前缀和鉴权策略在 `gateway.configFrom.key` 指向的网关文档中维护。更改 stack 中的路由前缀时，同步该文档的 `routes`。使用静态发现时，更改服务**容器端口**还需同步 `discovery.static.services` 中对应的端口 |
| 宿主机 HTTP 映射 | 在 `services.catalog.http.publish` 填写或删除宿主机地址，运行 `goairix stack up`。例如从 `127.0.0.1:8081` 改为 `127.0.0.1:8082` 只改变本机直连地址，托管网关仍使用服务的容器端口 |

对使用 etcd 的目标，`stack dev` 在构建成功后、替换容器前，会使用该目标的运行时读取凭据检查其 key。服务按项目配置检查完整性，托管网关按当前已部署服务检查路由和静态上游。key 已删除、凭据无法读取，或配置不符合要求时，命令会保留旧容器；恢复远程配置后再重试。源码构建失败时旧实例也会继续运行。替换实例期间服务可能短暂不可用；若新实例启动失败，可用 `goairix stack status` 查看待恢复的服务，修正配置后重新执行重载命令。

## 接入已有基础设施

### 使用已有 etcd

已有集群在 `backends` 声明为 `external`。以下为替换托管后端的清单片段，端点、十六进制集群 ID 和证书路径需换成实际值。集群端点应从消费方容器可达。账号配置填写环境变量名，实际值在运行命令的环境中提供。

```yaml
backends:
  shared:
    driver: etcd
    mode: external
    clusterID: "1a2b3c4d5e6f7890"
    endpoints:
      - "https://etcd-1.internal:2379"
      - "https://etcd-2.internal:2379"
    tls: {caFile: local/etcd-ca.pem}
configCenter:
  backend: shared
  keyPrefix: /shop/config
  auth: {usernameEnv: CONFIG_READER, passwordEnv: CONFIG_READER_PASSWORD}
  publishAuth: {usernameEnv: CONFIG_WRITER, passwordEnv: CONFIG_WRITER_PASSWORD}
```

启动时 CLI 先用读取凭据检查服务 key。已有配置保留原值；缺失时，CLI 使用 `configCenter.publishAuth` 在目标 key 上执行事务，仅当 key 仍不存在时写入。首次创建需要该 key 的读写权限。托管网关使用外部 etcd 时，可同样在 `gateway.configFrom` 下用 `auth` 和 `publishAuth` 分开配置读取和发布账号。省略相应凭据时沿用后端的 `auth`。业务配置、网关配置、HTTP 注册和 gRPC 注册可以引用同一后端名称，也可以分别引用独立集群。同一集群中应为这些用途分配独立的 key 或前缀。

### 使用已有 HTTP 网关

在 stack 清单中设置 `gateway.mode: external` 和 `gateway.baseURL`。网关由其维护者运行和更新。旧版生成的 `.goairix/gateway-routes.yaml` 片段已停用。请在维护方的完整配置中管理路由和上游。根据网关获取上游地址的方式选择接入模式。

| 网关如何找到上游 | stack 如何接入 |
| --- | --- |
| 静态地址 | 设置 `discovery: static`，为服务填写从网关可达的 `http.publish` 和路由。网关维护者在自己的完整配置里设置 `routes`，并把 `discovery.static.services` 的上游指向该发布地址 |
| etcd 实例发现 | 设置 `discovery: registry`，让 `registry.http` 指向网关订阅的集群和前缀。服务需要 `gateway` 组件和已开启的 HTTP 监听。填写共享的 `network.external` 和真实 `app.name` 对应的 `gateway.pools` 策略 |

静态接入可以直接使用前面生成的 `greeter`。将以下字段合并进 stack 清单，把 `192.0.2.10` 换成部署主机上网关可达的实际 IP。服务在容器内仍监听自己的 HTTP 端口。

```yaml
gateway:
  mode: external
  baseURL: "https://gateway.internal"
  configFrom: {type: file}
  discovery: static
services:
  greeter:
    path: ../greeter
    http:
      publish: "192.0.2.10:18081"
      route: {prefix: /api/greeter, stripPrefix: true}
```

动态接入的清单片段如下。示例中的 `shared` 指上面声明的已有后端，`shop-edge` 是网关已加入的 Docker 网络。若 etcd 开启鉴权，为读取网关完整配置和注册实例配置各自的凭据。

```yaml
network: {external: shop-edge}
registry:
  http: {backend: shared, prefix: /shop/http}
gateway:
  mode: external
  baseURL: "https://gateway.internal"
  configFrom: {type: etcd, backend: shared, key: /shop/config/gateway.yaml}
  discovery: registry
  pools: {orders: dedicated}
```

`orders` 必须与服务的 `app.name` 一致。选择 `dedicated` 时，CLI 会检查池中是否已有其他实例。网关维护者允许共用同一池时可选 `join`。已有路由的目标和前缀剥离设置须与清单匹配。使用文件时，将维护者提供的完整配置放入 stack 目录，并设置 `configFrom: {type: file, file: local/gateway.yaml}`。使用 etcd 时，维护者需事先发布完整配置。stack 从该文件或 key 读取配置，校验路由绑定。选择 `join` 时必须能核实现有路由。

可在服务的 `http` 绑定中配置只读探测，例如 `probe: {path: /api/orders/version, contains: "orders-service"}`。使用该服务真实存在且能识别上游的接口，`status` 才能验证实际转发。HTTPS 探测需要令牌时，可用 `bearerEnv` 引用环境变量。

`probe.path` 从服务的路由前缀开始。例如，服务路由为 `/passport`，只读接口为 `/hello` 时，填写 `/passport/hello`。托管网关的 `server.route_prefix` 为 `/v1` 时，`status` 会请求 `/v1/passport/hello`。它从运行中网关挂载的配置文件或启动时绑定的 etcd key 读取全局前缀，无法确认前缀时会显示“尚未验证”。使用外部网关时，请把公共入口前缀写入 `gateway.baseURL`，例如 `https://gateway.internal/v1`。

### 配置服务间 gRPC 直连

在调用方项目的 `grpc_client.targets` 中声明逻辑目标名，让业务代码使用该目标连接。在 stack 的 `services.<调用方>.grpcClients` 中为已有目标指定部署地址或发现名。下面两行是可选写法，分别对应两个逻辑目标。

```yaml
grpcClients:
  inventory: {mode: fixed, address: "inventory.internal:3000"}
  user: {mode: discovery, serviceName: example-user.HelloService}
```

固定地址需要 `grpc-client`。动态发现还需要 `registry` 和 `registry.grpc` 绑定。发布方选择 `grpc-server,registry` 并启用监听后可设置 `grpc.register: true`。调用方使用服务发布的契约构造客户端，直接连接目标实例。HTTP 网关只参与 HTTP 请求转发。

可以对照两个公开示例查看实际调用链。[example-order](https://github.com/goairix/example-order) 提供 HTTP 入口并调用 [example-user](https://github.com/goairix/example-user) 的 gRPC 服务。部署这两个示例时还需准备业务容器能访问的 RabbitMQ，并用各服务的 `envFile` 传入 `MQ_AMQP_HOST`、`MQ_AMQP_PORT`、`MQ_AMQP_USERNAME`、`MQ_AMQP_PASSWORD` 和 `MQ_AMQP_VHOST`。

## 日常操作与排查

以下 Make 目标属于生成的服务，应在服务根目录执行。

| 任务 | 命令与说明 |
| --- | --- |
| 准备开发环境 | `make init` 安装开发工具和钩子，并在缺少 `.env` 时从示例创建。`make install-hooks` 可在重新检出后单独安装钩子 |
| 修改装配或本地热重载 | `make wire` 更新 Wire 生成代码，`make run` 生成装配后用 Fresh 监听源码 |
| 检查代码 | `make test` 和 `make lint`。带 gRPC 服务端的项目还会在 `make test` 时测试独立的 `api` 模块 |
| 维护 gRPC 契约 | 在服务根目录运行 `make proto` 和 `make proto-breaking`。服务拥有自己的 `api/go.mod`，同仓库根目录项目可用 `api/v0.1.0` 格式的标签发布契约。具体导入、版本及兼容规则见生成项目的 `api/README.md` |

Wire 装配代码和所选协议的 Go 绑定随服务提交。团队成员检出服务后可直接构建和测试。首次生成或追加组件所用的 Wire、Buf 等工具由模板包中的 `tooling/versions.lock` 锁定，CLI 在临时目录运行 `tooling/generate.sh`。日常修改装配或契约时，服务的 Makefile 使用开发者 `PATH` 中的工具。[模板包的工具目录](../internal/scaffold/templates/tooling/)

| 遇到的情况 | 检查位置 |
| --- | --- |
| `goairix add` 找不到项目记录 | 切换到含 `.goairix.yaml` 的服务根目录。文件原已纳入 Git 时，从项目历史恢复 |
| 旧项目找不到模板或校验失败 | 检查锁定版本的 Release 是否包含 `goairix-templates.zip` 及当前网络。若报缓存损坏，按诊断清理对应缓存项再重试，并保留项目锁原值 |
| 新模块生成后请求返回 404 | 检查模块集合、Wire 生成结果和 HTTP 路由注册。模块命令只生成代码骨架 |
| 预览显示 Gateway off | 核对服务的 HTTP 组件和监听开关。动态网关还需 `gateway` 组件及正确的池分配，外部静态网关还需可达的发布地址 |
| 更换端口后仍无法启动 stack | 检查网关 `listen`、各服务 `http.publish` 和宿主机实际占用。在 stack 根目录重新运行 `goairix stack plan`，再运行 `up` |

[返回项目首页](../README.md)
