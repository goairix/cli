# Goairix CLI

`goairix` 按组件生成独立的 Go 服务，也可以给已经投入开发的服务追加组件。新项目沿用 app 的 DDD 分层，以 Hello 作为唯一的业务模块。

## 快速开始

需要 Git、Go 1.26.11、Linux 或 macOS。在 CLI 仓库根目录安装本地版本，然后在准备存放服务的目录运行以下命令。

```sh
GOWORK=off GOTOOLCHAIN=auto go install ./cmd/goairix
goairix new greeter --module corp.example/platform/greeter/v2 --components http
cd greeter
make run
```

访问 `http://localhost:8080/hello?name=Goairix` 可得到 `{"greeting":"Hello, Goairix!"}`。运行配置位于 `configs/config.yaml`。新服务以 `main` 初始化 Git，首次提交由开发者创建。克隆到另一台机器后运行 `make install-hooks`。

## 选择组件

```sh
goairix new greeter-api
goairix new greeter-api --module corp.example/greeter --components gateway,grpc-client,registry --dry-run
goairix version
```

| 选择值 | 装配结果 |
| --- | --- |
| `http`、`websocket` | Gin HTTP 或带握手鉴权的 WebSocket 入口 |
| `grpc-server`、`grpc-client` | gRPC 监听或出站连接，`grpc` 同时选择两者 |
| `health` | 独立健康监听，可单独启动 |
| `gateway` | 自动带入 HTTP，监听就绪后可向网关发布实例 |
| `registry` | 为已选的 gRPC 角色提供发布或服务发现 |
| `database`、`redis` | SQL 问候语仓储、缓存与未命中回源 |
| `storage` | 文件存储、分片上传与对象存储驱动 |
| `mq` | 支持内存与 RabbitMQ，配合 `redis` 可使用 Redis 消息驱动 |
| `config-center`、`observability` | 可选远程配置与 OpenTelemetry |

每个服务至少选择一个 HTTP、WebSocket、gRPC 服务端、健康监听或 MQ 入口。工具和依赖在首次使用时下载。日常运行只启动配置中启用的组件。

## 生成项目的结构

进程从 `main.go` 进入 `cmd/app.Execute`。与 app 一样，`internal/di` 在监听前校验依赖、打开已启用的资源；协议监听、实例发布和停机排空由 `cmd/app` 管理。Hello 是唯一的示例业务，HTTP 请求经过以下路径。

```text
internal/interfaces/http/router
  → internal/interfaces/http/handler/hello
  → internal/application/hello/service
  → internal/domain/hello/service
  → internal/domain/hello/repository
```

仓储实现位于 `internal/infrastructure/persistence/repository`，通过 `internal/di/modules/hello.go` 和 Wire 装配。选中 gRPC 后会生成 `api/proto`、客户端 stub、`internal/interfaces/grpc/service` 和独立的 gRPC server。公共配置、日志、监听器和维护脚本沿用模板锁记录的 app 提交。

## 给已有项目添加业务模块

在 `goairix new` 创建的项目根目录执行。模块名使用小写字母和数字，以字母开头。

```sh
goairix module add user --dry-run
goairix module add user
```

命令生成 `internal/domain/user` 的模型和领域服务、`internal/application/user` 的 DTO 和应用服务，以及 `internal/di/modules/user.go` 中的 `UserModuleSet`。在已选 HTTP 的项目中，还会生成 `internal/interfaces/http/handler/user` 和对应的请求、响应 DTO。gRPC 服务端、WebSocket 和 MQ 各自生成对应的适配器；仅选出站 gRPC 或健康监听时，这些组件没有业务协议入口。

新增模块使用项目自己的 Go 模块路径，沿用项目记录的组件选择和模板锁。首次添加生成构造函数和类型，业务字段和用例由开发者定义。需要对外提供服务时，在项目的 Wire 注入器中引用 `modules.UserModuleSet`，再显式注册路由、RPC 方法或消费者。预览列出将新增的文件；遇到同名模块或路径冲突即退出。正式写入前在独立副本中编译。

## 给已有项目追加组件

在 `goairix new` 创建的项目根目录执行。

```sh
goairix add redis --dry-run
goairix add redis
goairix add grpc-client registry
```

将 `.goairix.yaml` 随源码提交。升级 CLI 后，`add` 仍按该记录中的版本、SHA-256 和 app 提交解析模板。若内置包不同，CLI 会检查本机缓存，再从官方同一 tag 的 Release 下载并校验归档。预览列出变更路径和配置键，正式追加在隔离副本里生成、构建和测试。启用新增的外部连接前先填写部署配置。遇到冲突时，按命令给出的文件和键检查本地改动。

## 维护模板与发布

`internal/scaffold/templates/manifest.json` 列出模板来源、归属、生成路径、权限、依赖和 app 基线。更新时按基线 diff 审查下列路径，并更新受影响的生成组合。

| app 上游 | CLI 对应内容 |
| --- | --- |
| `main.go`、`cmd/app`、`internal/di` | 启动入口、Wire、监听与释放顺序 |
| `internal/infrastructure/{config,pkg,server}` | 运行配置、客户端和服务端适配器 |
| `api`、`scripts/hooks`、根目录工程文件 | 按组件生成协议、工具锁与提交检查 |

```sh
GOWORK=off GOTOOLCHAIN=auto go test -timeout 30m ./...
GOWORK=off GOTOOLCHAIN=auto go test -race -timeout 30m ./...
GOWORK=off GOTOOLCHAIN=auto go run ./cmd/templatepack -tag v0.2.0 -o goairix-templates.zip
```

集成测试在临时目录中实际构建服务，数据库、消息和发现用例使用 Docker。也可为已有的临时服务提供 `GOAIRIX_TEST_ETCD`、`GOAIRIX_TEST_MYSQL`、`GOAIRIX_TEST_POSTGRES`、`GOAIRIX_TEST_REDIS` 和 `GOAIRIX_TEST_RABBIT`。SQL 测试在名为 `hello` 的测试库建表。MySQL 使用 root 和 `FIXTURE_MYSQL_PASSWORD`，PostgreSQL 使用 postgres 和测试密码 `fixture`。

骨架验收以 `internal/scaffold/testdata/app-layout.tsv` 为基准，逐项列出对应 app 提交的 Git 路径和 blob。直接移植的公共文件验内容，按组件裁剪的文件验归属，原业务和上游专用测试有单独标记。配置默认值与该提交的 `configs/config.yaml` 对照。变更 app 基线时一起审查并更新这两份快照，再运行组件矩阵和 hooks 测试。

本地 v0.2.0 模板补齐了 app 的公共骨架。v0.1.0 生成的项目保留原模板锁，升级 CLI 后可以继续使用 `add`。如需迁移已有项目的目录结构，可在另一目录生成相同组件的新骨架，将原项目业务和运行配置移植过去并测试。

发布时同步更新 CLI 版本与模板清单版本。Release 说明记录上一版和本版的 app 提交、受影响组件，以及老项目继续使用原包或显式迁移所需的操作。tag 工作流构建 Linux 和 macOS 的 amd64、arm64 二进制，归档与 SHA256SUMS 随同一 Release 保存。历史项目追加组件时需要对应的原始归档。
