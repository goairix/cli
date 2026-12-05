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
| `gateway` | 自动带入 HTTP，监听就绪后可向网关发布实例 |
| `registry` | 为已选的 gRPC 角色提供发布或服务发现 |
| `database`、`redis` | SQL 问候语仓储、缓存与未命中回源 |
| `storage` | 文件存储、分片上传与对象存储驱动 |
| `mq` | 进程内消息或 RabbitMQ 收发 |
| `config-center`、`observability` | 可选远程配置与 OpenTelemetry |

每个服务至少选择一个 HTTP、WebSocket、gRPC 服务端或 MQ 入口。工具和依赖在首次使用时下载。日常运行只启动配置中启用的组件。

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
GOWORK=off GOTOOLCHAIN=auto go run ./cmd/templatepack -tag v0.1.0 -o goairix-templates.zip
```

集成测试在临时目录中实际构建服务，数据库、消息和发现用例使用 Docker。也可为已有的临时服务提供 `GOAIRIX_TEST_ETCD`、`GOAIRIX_TEST_MYSQL`、`GOAIRIX_TEST_POSTGRES`、`GOAIRIX_TEST_REDIS` 和 `GOAIRIX_TEST_RABBIT`。SQL 测试在名为 `hello` 的测试库建表。MySQL 使用 root 和 `FIXTURE_MYSQL_PASSWORD`，PostgreSQL 使用 postgres 和测试密码 `fixture`。

发布时同步更新 CLI 版本与模板清单版本。Release 说明记录上一版和本版的 app 提交、受影响组件，以及老项目继续使用原包或显式迁移所需的操作。tag 工作流构建 Linux 和 macOS 的 amd64、arm64 二进制，归档与 SHA256SUMS 随同一 Release 保存。历史项目追加组件时需要对应的原始归档。
