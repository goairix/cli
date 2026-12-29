# 组件目录、模块/Proto 脚手架与 DDD 架构红线

需要选择/追加组件、新增业务模块或 Proto 契约、或修复 `goairix check` 违规时查阅本文件。

## 目录
- [13 个组件与 3 个别名依赖图](#13-个组件与-3-个别名依赖图)
- [业务模块脚手架（`goairix module add`）](#业务模块脚手架goairix-module-add)
- [Proto 契约脚手架与发版（`goairix proto`）](#proto-契约脚手架与发版goairix-proto)
- [`goairix check` 强制检查规则（DDD AST + `go.mod`）](#goairix-check-强制检查规则ddd-ast--gomod)

---

## 13 个组件与 3 个别名依赖图

### 别名与预设
| 别名 | 展开结果 | 可用位置 |
| --- | --- | --- |
| `base` | `http`, `health` | `new`、`stack service new` 省略 `--components` 时的默认值 |
| `grpc` | `grpc-client`, `grpc-server` | `new`、`stack service new`、`add` |
| `full` | 全部 13 个组件（与 `goairix/app` 对齐） | `new`、`stack service new`、`add` |

### 13 个具体组件清单与依赖约束
创建或追加组件后，服务**至少必须包含一个服务入口（entries）**：`http`、`grpc-server`、`mq`、`websocket`、`health` 中的至少一个。

| 组件 | 类别 | 强制依赖 | 说明 |
| --- | --- | --- | --- |
| `http` | 入口 | 无 | Gin HTTP API 服务与路由/验证器 |
| `health` | 入口 | 无 | 独立健康探针服务（`/startupz`、`/livez`、`/readyz`、`/healthz`、`/-/drain`，由 `lifecycle.Manager` 驱动优雅停机） |
| `websocket` | 入口 | 无 | WebSocket 实时连接服务（含 JWT 鉴权） |
| `grpc-server` | 入口 | 无 | gRPC 服务端 + 独立 `api/` 子模块（Buf + Proto 生成） |
| `mq` | 入口 | 无 | 消息队列发布/消费（内置内存驱动与 RabbitMQ 驱动） |
| `grpc-client` | 能力 | 无 | gRPC 下游客户端连接池（`rpc.Client`） |
| `gateway` | 能力 | **自动引入 `http`** | 将服务 HTTP 实例接入 `goairix/gateway`（含 etcd 注册 SDK） |
| `registry` | 能力 | **要求至少存在 `grpc-client` 或 `grpc-server` 之一** | 基于 etcd 的 gRPC 服务注册与发现 |
| `database` | 能力 | 无 | GORM（PostgreSQL / MySQL）+ gormigrate 迁移 + 事务管理端口 |
| `redis` | 能力 | 无 | go-redis 客户端、分布式锁与缓存适配器 |
| `storage` | 能力 | 无 | 对象存储（MinIO / S3 / 阿里云 OSS / 腾讯云 COS / 华为云 OBS） |
| `config-center` | 能力 | 无 | 支持本地静态配置或 etcd 动态配置中心 |
| `observability` | 能力 | 无 | OpenTelemetry 链路追踪、指标与结构化日志 |

### 组合增强模块（CLI 自动装配）
同时选中以下组合时，CLI 自动引入额外集成依赖：
- `grpc-client` + `registry` → 自动引入 `github.com/goairix/registry/grpc`（支持零配置 `clients.Dial("<app>.<Service>")`）
- `mq` + `redis` → 自动引入 `github.com/goairix/mq/adapters/redis/v2`
- `observability` + `http` → 自动引入 `otelhttp` HTTP 埋点

---

## 业务模块脚手架（`goairix module add`）

### 命名规则
- 正则：`^[a-z][a-z0-9]*$`，最长 100 字符，不可为 Go 关键字。
- **保留名（拒绝）**：`main`、`init`、`internal`、`vendor`、`testdata`、`shared`、`secrets`、`uploads`。

### 生成文件布局（随已启用组件动态增减）
以 `goairix module add billing` 为例：
- **始终生成**：
  - `internal/domain/billing/model/billing.go`（领域模型）
  - `internal/domain/billing/service/billing.go`（`BillingDomainService`）
  - `internal/application/billing/service/billing.go`（`BillingApplicationService`）
  - `internal/application/billing/dto/command/billing.go`（`BillingCommand`）
  - `internal/application/billing/dto/response/billing.go`（`BillingResponse`）
  - `internal/di/modules/billing.go`（`BillingModuleSet`），并**自动 AST 注入**到 `internal/di/module.go`
- **启用 `database` 时生成**（未启用 `database` 但传 `--with-repo` 时仅生成接口 + 内存仓储实现，不生成实体）：
  - `internal/domain/billing/repository/billing.go`（`BillingRepository` 接口）
  - `internal/infrastructure/persistence/entity/billing/billing.go`（持久化实体）
  - `internal/infrastructure/persistence/repository/billing/billing.go`（SQL / 内存仓储实现）
- **按协议组件生成**：
  - `http`：`internal/interfaces/http/{dto/request,dto/response,handler}/billing/billing.go`
  - `grpc-server`：`internal/interfaces/grpc/service/billing.go`
  - `websocket`：`internal/interfaces/websocket/billing/handler.go`
  - `mq`：`internal/application/billing/event/handler/handler.go`

### 生成后必须手工挂载的入口（`goairix module add` 不会自动改这些文件）
完成挂载后务必执行 `goairix gen` 重新生成 Wire：
1. **HTTP**：在 `internal/interfaces/http/register.go` 注册 `<Title>Handler`，并在 `internal/interfaces/http/router/router.go` 挂载路由。
2. **gRPC**：执行 `goairix proto new <name>` → 嵌入 `Unimplemented<Title>ServiceServer` → 在 `internal/interfaces/grpc/grpc.go` 的 `Bind()` 中注册并 `return RegisterMetadata()`。
3. **Database**：在 `internal/infrastructure/migration/migration.go` 为新表注册迁移脚本。
4. **WebSocket**：在 `internal/interfaces/websocket/` 挂载新处理器。
5. **MQ**：在事件消费者注册表中订阅新事件处理器。

---

## Proto 契约脚手架与发版（`goairix proto`）

### `goairix proto new <name>`
- 前置条件：服务已启用 `grpc-server`（否则先 `goairix add grpc-server`）。
- 命名规则：`^[a-z][a-z0-9]*$`，不可为 Go 关键字或保留名（`common`、`shared`、`internal`、`main`、`init`、`vendor`、`testdata`）。
- 生成路径：`api/proto/<name>/v1/<项目前缀>_<name>.proto`（带项目唯一前缀防止多服务 Proto 描述符全局冲突）。
- 自动设置 `package <namespace>.<name>.v1;` 与 `option go_package = "<module>/api/generated/go/proto/<name>/v1;<name>v1";`，并默认调用 `goairix gen` 生成 `.pb.go` 与 `_grpc.pb.go`（传 `--no-gen` 跳过）。

### `goairix proto release [patch|minor|major|vX.Y.Z]`
- 前置条件：仓库已有至少一次提交，且 `api/` 目录工作区干净（必须先提交 `.proto` 与生成的 `.pb.go`）。
- 自动检查：若存在 `api/buf.yaml` 且本机找到 `buf`，先跑 `buf lint`；若存在历史 `api/v*` 标签且未传 `--skip-breaking`，会用 `git archive` 对比历史标签执行 `buf breaking`（升级 `major` 版本会自动放行 breaking 变更）。
- 版本递增规则：
  - 省略参数：无历史标签 → `v0.1.0`；有历史标签 → `patch` 递增。
  - 传 `patch` / `minor` / `major`：按 SemVer 递增（无历史标签时 `major` → `v1.0.0`，`patch`/`minor` → `v0.1.0`）。
  - 传精确版本号（如 `v0.2.0` 或 `0.2.0`）：必须严格大于当前最新 `api/v*` 标签。
- 创建附注标签 `api/vX.Y.Z` 后，推送该标签并在工作区根目录运行 `goairix stack proto sync` 更新所有调用方。

---

## `goairix check` 强制检查规则（DDD AST + `go.mod`）

`goairix check`（以及 `pre-commit` 中的 `goairix check --staged`）会用 Go AST 扫描非测试 `.go` 文件（`*_test.go` 跳过）并解析 `go.mod`；**以下违规直接导致退出码 `1`**：

### 1. DDD 分层导入红线（`ddd_violations`）
| 所在层 | 禁止导入的内部包 | 禁止导入的外部框架 |
| --- | --- | --- |
| `internal/domain/**` | `internal/application`, `internal/interfaces`, `internal/infrastructure`, `internal/di` | `github.com/gin-gonic/gin`, `gorm.io/gorm`, `google.golang.org/grpc`, `github.com/gorilla/websocket`, `github.com/rabbitmq/amqp091-go`, `github.com/redis/go-redis/` |
| `internal/application/**` | `internal/interfaces`, `internal/di`, `internal/infrastructure/persistence` | （应通过领域 `repository/` / `port/` 接口解耦） |
| `internal/interfaces/**` | `internal/infrastructure/persistence`（禁止绕过应用层直接访问持久化） | 无额外禁止 |

> 业务调用方向固定为：**`interfaces` → `application` → `domain`**；`infrastructure` 实现 `domain` 中定义的 `repository/` 与 `port/` 接口，由 `internal/di/` 注入。

### 2. `go.mod` 卫生红线（`local_replace_violations` vs `placeholder_deps`）
- **强制阻断（错误）**：`go.mod` 中任何指向**绝对路径**或**跨仓库相对路径**（`..` 或 `../...`）的 `replace` 指令。
  - 允许例外：指向同仓库内 `./api` 子模块的 `replace <ownModule>/api => ./api`。
- **发布前警告（不阻断，但 `context --json` 会进 `warnings`）**：`require` 中指向**其他服务** `/api` 且版本为 `v0.0.0` 的开发占位依赖（提测/CI 前须执行 `goairix proto release` + `goairix stack proto sync`）。

### 3. 治理与新鲜度检查（非阻断指标）
- `template_up_to_date`：比对 `.goairix.yaml` 与内置模板 `sha256`（落后时用 `goairix upgrade --dry-run`）。
- `skill_status`：`ok` / `outdated` / `missing`（检测 `.agents/skills/goairix-cli/` 全套文件是否与当前 CLI 内置一致，落后时用 `goairix skill install --update`）。
- `hooks_configured`：检查 `git config --local core.hooksPath == scripts/hooks`。
- `golangci_present`：检查 `.golangci.yml` 是否存在。
- 工作区额外检查：`dep_drifts`（跨服务 `github.com/goairix/*` 版本不一致）与 `shared_database_warnings`（多服务共用同一数据库同时开启自动迁移）。
