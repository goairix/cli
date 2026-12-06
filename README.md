# Goairix CLI

用 `goairix new` 创建采用 DDD 分层的 Go 服务，用 `goairix add` 给已有服务追加基础设施组件，用 `goairix module add` 为新的业务模块生成代码。项目模板随 CLI 分发，生成的服务使用自己的 Go module 路径，可以独立构建和运行。

## 安装

在 macOS 或 Linux 上准备 Go 1.26.11 和 Git，即可在任意目录安装最新发布版：

```sh
go install github.com/goairix/cli@latest
```

Go 按包路径的最后一段命名可执行文件，因此根包安装为 `cli`。首次安装后，在同一目录创建 `goairix` 命令名，之后升级只需重跑安装命令。

```sh
bindir="$(go env GOBIN)"
if [ -z "$bindir" ]; then
  gopath="$(go env GOPATH)"
  bindir="${gopath%%:*}/bin"
fi
ln -s cli "$bindir/goairix"
export PATH="$bindir:$PATH"
goairix version
```

将 Go 的可执行目录加入 shell 启动配置中的 `PATH`，新终端也能找到命令。已有其他名为 `cli` 的工具时，可选用 `go install github.com/goairix/cli/cmd/goairix@latest` 直接安装为 `goairix`，省去软链接。

在已依赖本包的 Go 模块内，`go install github.com/goairix/cli` 会安装该模块选定的版本。

## 创建第一个 HTTP 服务

在准备存放项目的目录执行。用 `--go-module` 指定自己的 Go module 路径，它会同时写入 `go.mod` 和生成代码的 import。

```sh
goairix new greeter --go-module example.com/team/greeter --components http
cd greeter
GOWORK=off go run .
```

在另一个终端验证 Hello 接口：

```sh
curl 'http://localhost:8080/hello?name=Goairix'
# {"greeting":"Hello, Goairix!"}
```

`new` 会初始化 Git 的 `main` 分支并安装提交钩子。运行配置在 `configs/config.yaml`。将 `.goairix.yaml` 随代码提交，它记录组件选择、模板版本、摘要和 app 基线。检出服务后执行 `make init` 可准备开发工具、安装钩子并从示例创建本地 `.env`。将 Go 可执行目录加入 `PATH` 后，`make run` 会重新生成 Wire 装配，随后通过 Fresh 监听源码变化并重启服务。

## 生成项目的结构

当前模板以 `goairix/app@326935d` 为基线。业务目录只包含 `hello`，从接口层调用应用用例、领域服务和仓储。Wire 在 `internal/di/wire.go` 中通过一个 `initApp` 装配整个服务。所选组件的启停由生成项目的配置控制。

| 路径 | 在项目中的职责 |
| --- | --- |
| `main.go`、`cmd/app/` | 进程入口、配置路径、启动与优雅关闭 |
| `configs/`、`.env.example` | 默认配置和可用的环境变量。只生成所选组件的配置 |
| `internal/interfaces/` | HTTP、gRPC 和 WebSocket 入站协议适配，随组件生成 |
| `internal/application/hello/`、`internal/domain/hello/` | Hello 用例、领域规则与仓储契约 |
| `internal/infrastructure/` | 配置、资源生命周期所用的适配器、仓储实现和服务监听 |
| `internal/di/` | Wire 的 `initApp`、基础设施 provider 及 `modules/hello.go` 业务集合 |
| `Makefile`、`dev-run.conf`、`scripts/` | 日常生成、热重载、测试、Git hooks，以及 gRPC 项目使用的 IDE 配置 |

选择 `grpc-server` 后，服务同时拥有独立的 `api/go.mod`、Hello 协议和生成的客户端。首次创建时根模块从同仓库的 `./api` 加载契约，可直接构建。如何独立发布契约、供其他服务按版本引用，见生成项目的 `api/README.md`。

## 选择和追加组件

交互终端可以运行 `goairix new greeter`，按提示填写 module 和组件。脚本中显式传入 `--go-module` 和以逗号分隔的 `--components`。至少选择一个运行入口：HTTP、gRPC 服务端、WebSocket、健康监听或 MQ。

| 组件 | 用途 |
| --- | --- |
| `http`、`websocket`、`health` | HTTP 服务、WebSocket 服务、独立健康监听 |
| `grpc-server`、`grpc-client` | gRPC 服务端、出站客户端。`grpc` 同时选择两者 |
| `gateway`、`registry` | HTTP 网关接入（自动选择 HTTP）、gRPC 实例注册与发现 |
| `database`、`redis`、`storage` | SQL 数据库、Redis 缓存和文件存储 |
| `mq` | 消息发布和消费 |
| `config-center`、`observability` | 远程配置和 OpenTelemetry 可观测性 |

给已有服务追加组件时，在带有 `.goairix.yaml` 的项目根目录运行：

```sh
goairix add redis --dry-run
goairix add redis
```

预览会列出涉及的文件和配置键。正式追加时，CLI 使用项目锁定的模板，在副本中生成、构建并测试；与本地修改冲突时会报告具体位置。升级 CLI 后仍可追加组件，缺少历史模板时会从对应 Release 下载并校验。连接外部服务前，在项目配置中填写地址和凭据并启用对应组件。

使用 Redis 保存本地分片上传状态时，本版与 app 共用默认前缀 `fs:multipart:`。旧模板项目继续用原锁追加组件时仍使用原前缀。若手工迁移已上线的骨架，先完成使用旧项目前缀的在途上传，或迁移对应的 Redis 状态。

## 添加业务模块

新服务自带一个可运行的 Hello 模块。从项目根目录添加自己的业务模块：

```sh
goairix module add user --dry-run
goairix module add user
```

以启用了 HTTP 的项目为例，新增文件分布如下：

```text
internal/
├── interfaces/http/
│   ├── handler/user/         # 入口处理器
│   ├── dto/request/user/     # HTTP 请求
│   └── dto/response/user/    # HTTP 响应
├── application/user/
│   ├── service/              # 用例编排，调用领域服务
│   └── dto/{command,response}/
├── domain/user/
│   ├── model/                # 业务模型
│   └── service/              # 领域规则
└── di/modules/user.go        # Wire provider 集合 UserModuleSet
```

模块名以小写字母开头，后续可用小写字母和数字。正式写入前，CLI 在项目副本中编译 `internal` 下的代码和测试文件，并用 `wireinject` 构建标签检查 DI 包。同名模块、目标路径已存在或声明重名时，命令会退出并保留已有文件。

适配器取决于项目已选的入站组件。只选出站 gRPC 时，CLI 会跳过 gRPC 服务端代码。CLI 根据项目锁定的模板选择目录布局。上图对应 app 分层布局，MQ 业务处理器放在 `internal/application/user/event/handler`。早期本地模板生成的项目沿用扁平包，应用服务位于 `internal/application/user/service.go`，业务模块的 Wire provider 位于 `internal/di/user_module.go`。

如果早期项目已经用 `internal/di/gateway.go` 声明业务模块的 `GatewayModuleSet`，先把该文件重命名为同目录的 `gateway_module.go`，再运行 `goairix add gateway`。

领域服务和应用服务的构造函数返回接口。添加模块后，在对应接口中定义用例或领域规则，并在默认实现中实现方法。当前模板在 `internal/di/module.go` 的 `ModulesSet` 汇总业务集合。接入实际用例时，把 `modules.UserModuleSet` 加入集合，让对应入口的构造函数接收处理器，运行 `make wire`，再注册 HTTP 路由、RPC 方法或消息订阅。生成骨架本身不会对外开放新接口。

## 工具如何工作

生成服务只需要安装 CLI、Go 和 Git。首次运行时需要能下载所选组件及其生成工具。服务提交了 Wire 代码和所选协议的 Go 绑定，其他开发者检出后可直接执行 `GOWORK=off go test ./...`。需要改装配或协议时，可在服务根目录运行以下命令。

| 命令 | 用途 |
| --- | --- |
| `make init` | 安装 Fresh、Wire 和钩子使用的 goimports、shadow、golangci-lint。gRPC 服务端另装 Buf 和两个 Go 代码生成插件 |
| `make wire`、`make wire-show` | 更新 `internal/di/wire_gen.go` 或查看 Wire 装配 |
| `make run` | 生成 Wire 并按 `dev-run.conf` 热重载 |
| `make proto`、`make proto-breaking` | gRPC 服务端检查、格式化、生成契约，或与已有 API 标签比较 |
| `make test`、`make lint` | 执行测试与静态检查。选择 gRPC 服务端时，`make test` 也覆盖独立的 `api` 模块 |

CLI 维护者在 `internal/scaffold/templates/` 下维护模板。公共骨架位于 `base/`，组件在 `components/`，`manifest.json` 记录来源、输出路径和权限。模板格式 3 的 `tooling/` 只供 CLI 在临时目录使用。

| CLI 内部文件 | 实际用途 |
| --- | --- |
| `tooling/versions.lock` | 指定每个可执行工具的命令、版本、源码和校验依据 |
| `tooling/source/go.mod.raw`、`go.sum.raw` | 锁定构建工具所用的 Go 模块图及校验和，例如可在 Go 1.26 下运行的 Wire 与 x/tools 组合 |
| `tooling/resolve.sh` | 按锁构建工具，按工具链、平台和锁摘要缓存。每次复用都检查可执行文件的摘要 |
| `tooling/publish.go.raw` | 将构建成功的可执行文件目录原子移入本机缓存，供并发生成复用 |
| `tooling/modules.sum` | 为生成项目的 Go 依赖提供已知校验和。与已有项目校验和冲突时，停止生成 |
| `tooling/generate.sh` | 在待生成的服务目录执行 Buf、整理依赖、运行 Wire。首次创建和追加组件都使用项目锁定模板包里的这份脚本 |

`GOAIRIX_TOOL_CACHE` 可指定可执行工具的缓存目录。模板归档单独按 `.goairix.yaml` 中的 SHA-256 校验和缓存。历史格式 1、2 的项目继续使用各自模板包里的生成流程。新项目的 Makefile 和 Git 钩子直接从 `PATH` 调用开发工具，团队成员可以在自己的开发环境使用它们。
