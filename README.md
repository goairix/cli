# Goairix CLI

用 `goairix new` 创建采用 DDD 分层的 Go 服务，用 `goairix add` 给已有服务追加基础设施组件，用 `goairix module add` 为新的业务模块生成代码。项目模板随 CLI 分发，生成的服务使用自己的 Go module 路径，可以独立构建和运行。

## 安装

在 macOS 或 Linux 上准备 Go 1.26.11 和 Git，然后执行以下命令安装最新版。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
```

安装后运行 `goairix version` 查看版本。

## 创建第一个 HTTP 服务

在准备存放项目的目录执行。用 `--go-module` 指定自己的 Go module 路径，它会同时写入 `go.mod` 和生成代码的 import。

```sh
goairix new greeter --go-module example.com/team/greeter --components http
cd greeter
GOWORK=off go run .
```

在另一个终端验证 Hello 接口：

```sh
curl 'http://localhost:8080/v1/hello?name=Goairix'
# {"code":200,"data":{"greeting":"Hello, Goairix!"},"message":"success","trace_id":"0123456789abcdef0123456789abcdef"}
```

每次请求都会生成或接续有效的 `trace_id`。上面的 ID 仅为示例。即使未选择可观测性组件，或运行时关闭 `monitor.enabled`，也可以通过响应中的 ID 查询同次请求的本地日志。

`new` 会初始化 Git 的 `main` 分支并安装提交钩子。运行配置在 `configs/config.yaml`。将 `.goairix.yaml` 随代码提交，它记录组件选择、模板版本、摘要和 app 基线。检出服务后执行 `make init` 可准备开发工具、安装钩子并从示例创建本地 `.env`。将 Go 可执行目录加入 `PATH` 后，`make run` 会重新生成 Wire 装配，随后通过 Fresh 监听源码变化并重启服务。

## 生成项目的结构

当前模板以 `goairix/app@5893996` 为基线。业务目录只包含 `hello`，从接口层调用应用用例、领域服务和仓储。Wire 在 `internal/di/wire.go` 中通过一个 `initApp` 装配整个服务。所选组件的启停由生成项目的配置控制。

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

预览会列出涉及的文件和配置键。正式追加时，CLI 使用项目锁定的模板，在副本中生成、构建并测试。与本地修改冲突时会报告具体位置。项目已改写的根目录 README 若与组件说明冲突，CLI 会保留本地文档并列出需要手动补充的组件。已删除的 README 也会保留删除状态。

如果项目已经替换 Hello 仓储，运行 `goairix add redis health` 会保留业务 Wire 绑定，并提示在哪里接入 Redis。health 会单独装配，设置 `server.health.enabled=true` 即可开启监听。

升级 CLI 后仍可追加组件，缺少历史模板时会从对应 Release 下载并校验。连接外部服务前，在项目配置中填写地址和凭据并启用对应组件。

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

## 用 Docker Compose 管理多个服务

`goairix stack` 把部署清单放在独立目录。HTTP 客户端可以访问网关，网关再把请求转给服务。服务之间通过 gRPC 直连，固定地址和 etcd 服务发现都可选。单项目的代码生成仍在各自目录里用 `goairix add` 和 `goairix module add`。

从各服务仓库的**上一级**执行下面的命令。交互终端可以在 `init` 向导里选网关、配置中心和注册发现，脚本中则先创建最小清单。

```sh
goairix stack init shop-dev
cd shop-dev

# 登记已有服务。--dry-run 先检查路径、模块与组件能力
goairix stack service add ../example-order --as order --dry-run
goairix stack service add ../example-order --as order
goairix stack service add ../example-user --as user

# 新服务默认生成在 ../greeter，可用 --dir 指定尚不存在的目录
goairix stack service new greeter --go-module example.com/shop/greeter --components http
goairix stack plan
```

`service add` 只读取已有项目的记录、Go module 和配置。部署时覆盖的值放在 stack 目录，包括 `goairix.stack.yaml`、镜像与构建输入锁 `goairix.stack.lock` 和本机的 `.goairix/`。前两份可纳入版本控制。实际口令由环境变量传入，服务专用的本地 env 文件可放到已忽略的 `local/`。

### 接入和创建服务时的默认配置

`stack service add` 和 `stack service new` 共用当前 stack 的默认绑定。`add` 读取已有项目的组件和监听开关，`new` 读取所选组件渲染出的项目配置。终端会先显示算出的绑定，回车即可接受，选 `yes` 可以逐项修改或关闭。脚本使用同一组默认值，`--dry-run` 可在写入前查看。`new` 使用新服务名作为别名。`add` 可用 `--as order` 指定别名，省略时取项目 `.goairix.yaml` 中的名称。

| 已有 stack 配置 | 添加服务时的默认行为 |
| --- | --- |
| `configCenter` | 有 `config-center` 组件的服务读取 `<keyPrefix>/<别名>`。例如前缀为 `/shop/config`，别名为 `order`，配置 key 就是 `/shop/config/order`。 |
| `gateway` | 为已开启的 HTTP 监听建议 `/api/<别名>`，转发时剥离前缀。若路由来自 etcd，沿用网关的 `routesFrom.key`。动态注册还要求服务具有 `gateway` 组件，并沿用 `registry.http` 的后端与前缀。 |
| 外部网关 | 动态模式按服务实际的 `app.name` 核对 `gateway.pools` 分配；静态模式需要填写网关可达的 `http.publish`。缺少这些接入条件时，预览会显示原因，服务可先独立登记。 |
| `registry.grpc` | 具有 `registry` 组件且已开启 gRPC 监听的服务，默认使用该后端和前缀注册。出站 gRPC 调用目标由各服务单独指定。 |

新建服务中断后，以原命令重试会沿用创建前确认的绑定。已登记的服务再次添加时沿用保存的条目，包括手工指定的 key、路由和已关闭的绑定。调整已登记服务时，编辑 `goairix.stack.yaml`，再用 `goairix stack plan` 检查。

### 本机启动网关和 etcd

下面的清单片段使用三成员 etcd，网关读取本地路由配置。先配置 stack 再执行 `service add`，可自动得到下列配置 key、网关路由和 gRPC 注册绑定。再按示例填写环境文件及出站 gRPC 目标，结合实际权限选择需要远端配置的服务。将 `members` 设为 `1` 可新建单成员开发集群。

```yaml
schemaVersion: 1
name: shop-dev
backends:
  shared: {driver: etcd, mode: managed, members: 3}
configCenter: {backend: shared, keyPrefix: /shop/config}
registry:
  http: {backend: shared, prefix: /shop/http}
  grpc: {backend: shared, prefix: /shop/grpc}
gateway:
  mode: managed
  listen: "127.0.0.1:8080"
  routesFrom: {type: file}
  discovery: registry
services:
  order:
    path: ../example-order
    envFile: local/rabbitmq.env
    configKey: /shop/config/order
    http: {route: {prefix: /api/order, stripPrefix: true}}
    grpcClients:
      user: {mode: discovery, serviceName: example-user.HelloService}
  user:
    path: ../example-user
    envFile: local/rabbitmq.env
    configKey: /shop/config/user
    grpc: {register: true}
```

两个公开示例还需要可从业务容器访问的 RabbitMQ。在 `local/rabbitmq.env` 中设置两者共用的 `MQ_AMQP_HOST`、`MQ_AMQP_PORT`、`MQ_AMQP_USERNAME`、`MQ_AMQP_PASSWORD` 和 `MQ_AMQP_VHOST`。模板、数据库、消息队列的选择及业务代码由各服务仓库维护。

```sh
goairix stack plan
goairix stack up --bootstrap
goairix stack status
curl 'http://127.0.0.1:8080/api/order/hello?name=Goairix'
goairix stack config publish order --file ./local/order.yaml
goairix stack down
goairix stack up
```

首次分配托管卷需要 `--bootstrap`。日常重启使用 `up`，`down` 保留数据卷。端口冲突、卷丢失、成员数或集群身份变化时，根据命令报告的资源修复后重试。停止部署和回收自有容器时读取上次操作记录，即使服务源码已移走也能执行。生成文件使用现代 Compose Specification，运行命令为 `docker compose`。

### 连接已有 etcd 和网关

在 `backends` 声明已有集群，填入维护者提供的十六进制 cluster ID 和每个可从消费方容器访问的 URL。按用途引用同名后端即可共享集群，也可给配置、HTTP 发现和 gRPC 发现分别指定后端。

```yaml
backends:
  shared:
    driver: etcd
    mode: external
    clusterID: "替换为实际十六进制集群ID"
    endpoints: ["https://etcd-1.internal:2379", "https://etcd-2.internal:2379"]
    tls: {caFile: local/etcd-ca.pem}
configCenter:
  backend: shared
  keyPrefix: /shop/config
  auth: {usernameEnv: CONFIG_READER, passwordEnv: CONFIG_READER_PASSWORD}
  publishAuth: {usernameEnv: CONFIG_WRITER, passwordEnv: CONFIG_WRITER_PASSWORD}
```

`up` 逐个核对端点和用途。托管后端按需初始化配置，已有集群由维护者管理。显式 `config publish` 只允许发布该服务绑定的业务 key，预览后的并发修改会导致发布失败。

- **已有静态网关**。设置 `gateway.mode: external`、`baseURL`、`routesFrom` 和 `discovery: static`。为服务声明 `http.publish`，使用网关可达的宿主地址。启动后查看 `.goairix/gateway-routes.yaml`，由网关维护者部署路由和上游配置。
- **已有动态网关**。设置 `discovery: registry`，在 `network.external` 填网关所在的 Docker 网络，`registry.http` 指向它已经订阅的 etcd 和前缀。为真实的 `app.name` 指定池策略，例如 `gateway.pools: {example-order: dedicated}`。专用池有其他实例时终止注册；显式选 `join` 允许加入共享池。加入前会核对已有路由的目标和前缀剥离设置。文件路由将维护方当前配置放在 stack 目录，并在 `routesFrom.file` 填写相对路径。etcd 路由直接读取声明的 key。业务进程启动前从网关网络验证其实际注册地址。同时使用远程配置时，CLI 会核对项目中的启动配置解码器，确保远端修改无法把监听或注册移到其他地址。自定义解码器未通过核对时，可按上面的静态上游方案接入。网关的路由文档仍由维护者发布。
- **验证转发**。在服务的 `http` 下可声明 `probe: {path: /api/order/version, contains: "order-service"}`。使用已有、只读且能识别上游的接口。`status` 核对 HTTP 状态和响应内容。受保护接口可用 `bearerEnv` 引用 HTTPS 探测凭据。
- **服务直连**。普通 HTTP 服务只需 `http.publish`。gRPC 服务端通过 `grpc.register` 决定是否发布实例。调用方可声明 `grpcClients.user: {mode: fixed, address: "user:9090"}` 指向已有业务目标，或使用上例的发现名。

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
