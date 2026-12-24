# `goairix.stack.yaml`（`schemaVersion: 2`）完整规范与运行机制

编辑或诊断多微服务工作区配置时查阅本文件。

> **严格校验警告**：`goairix.stack.yaml` 解析器开启了 YAML `KnownFields`，任何拼写错误或未定义的字段都会直接报错。修改后立即执行 `goairix stack status --json` 或 `goairix stack check --json` 验证语法、端口与路由冲突，再执行 `goairix stack sync` 刷新 `AGENTS.md` 拓扑块。

## 目录
- [顶层字段与命名约束](#顶层字段与命名约束)
- [中间件底座（`infra`）与默认值](#中间件底座infra与默认值)
- [托管网关（`gateway`）](#托管网关gateway)
- [业务服务（`services`）与共享数据库规则](#业务服务services与共享数据库规则)
- [容器镜像构建（`image`）与参数优先级](#容器镜像构建image与参数优先级)
- [运行时行为：端口、配置合成与 `etcd` 增量合并](#运行时行为端口配置合成与-etcd-增量合并)

---

## 顶层字段与命名约束

```yaml
schemaVersion: 2                      # 必填，当前固定为 2（v1 容器编排模式已废弃）
name: mall                            # 必填，^[a-z][a-z0-9-]*$，最长 63 字符
goVersion: "1.26.11"                  # 可选，需 >= 1.26.11；留空默认 1.26.11
goModulePrefix: github.com/acme/mall  # 可选，stack service new 省略 --go-module 时自动拼接 /<name>
goProxy: https://goproxy.cn,direct    # 可选，工作区统一 GOPROXY（建服务/测试/构建镜像自动生效）
modules:                              # 可选，额外纳入工作区 go.work 的本地共享 Go 模块目录（如 ./proto、./pkg）
  - ./proto
  - ./pkg
image: { ... }                        # 可选，工作区默认镜像构建配置
infra: { ... }                        # 可选，本地单节点容器或外部共享中间件
gateway: { ... }                      # 可选，宿主机原生 HTTP 网关
services: { ... }                     # 业务服务映射（alias -> Service）
```

**服务别名保留字（禁止用作 `services` 键名）**：
`gateway`、`etcd`、`etcd-manager`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`。

---

## 中间件底座（`infra`）与默认值

所有中间件均可选；`external: false`（默认）由 Docker Compose 托管本地单节点容器，`external: true` 连接已有外部实例（不启动本地容器）。
- **硬约束**：`host` 字段**仅在 `external: true` 时允许填写**；`port` / `uiPort` 为 `0` 或省略时自动分配无冲突宿主机端口（外部模式使用各自标准默认端口）。

| 中间件 | 受支持字段 | 默认镜像 / 账号 / 端口 | 自动注入到服务的行为 |
| --- | --- | --- | --- |
| `etcd` | `enabled`, `port`, `keyPrefix`（须 `/` 开头，默认 `/<name>`）, `ui`, `uiPort`, `uiImages.{backend,frontend}`（仅 `ui: true` 允许） | 本地端口默认 2379；UI 默认 18090（`etcd-manager`，未配 `uiImages` 则从官方仓库源码构建） | 注入配置前缀 `<keyPrefix>/config/`、gRPC 发现前缀、HTTP 发现前缀；启用 `grpc-client` 或 `registry` 的服务自动注入 `etcd.grpc` |
| `postgres` | `enabled`, `external`, `host`, `port`, `image`, `username`, `password`, `database` | `postgres:17-alpine` / `postgres`:`postgres` / 5432 | 自动建库并注入 `database.*` |
| `mysql` | `enabled`, `external`, `host`, `port`, `image`, `username`, `password`, `database` | `mysql:8.4` / `root`:`mysql` / 3306 | 自动建库并注入 `database.*` |
| `redis` | `enabled`, `external`, `host`, `port`, `image`, `password` | `redis:7-alpine` / 空密码 / 6379 | 自动注入 `redis.{main,cache,mq}` 及按服务隔离的 `key_prefix` |
| `rabbitmq` | `enabled`, `external`, `host`, `port`, `uiPort`, `image`, `username`, `password`, `vhost` | `rabbitmq:4-management-alpine` / `guest`:`guest` / vhost `/` / AMQP 5672 / UI 15672 | 自动注入 `message_queue.amqp.*` |
| `minio` | `enabled`, `external`, `host`, `port`, `uiPort`, `image`, `accessKey`, `secretKey`, `bucket` | `satantime/minio-server:RELEASE.2024-03-21T23-13-43Z` / `minioadmin`:`minioadmin` / bucket 默认 `<name>` / API 9000 / UI 9001 | 自动注入对象存储配置 |

---

## 托管网关（`gateway`）

```yaml
gateway:
  enabled: true
  path: ./gateway                              # 默认 ./gateway
  repo: https://github.com/goairix/gateway.git # 可选，缺失时 stack sync 自动克隆
  branch: main                                 # 可选，配合 repo
  listen: 127.0.0.1:8080                       # 默认 127.0.0.1:8080
  routePrefix: /v1                             # 可选，全局入口前缀（匹配业务路由前剥离）；留空不启用
  preserveRoutes: false                        # 可选，设为 true 时保留 gateway.yaml 既有路由表，且自动暴露/注册工作区 HTTP 服务
  discovery: registry                          # static（默认）| registry（需 infra.etcd.enabled: true）
  configMode: etcd                             # local | etcd（省略时：开 etcd 自动 etcd，否则 local）
  image: { ... }                               # 可选，覆盖顶层 image（支持 ServiceImageOverride 全部字段）
```

实际对外 URL 拼接规则：`http://<listen><routePrefix><service.route.prefix>/*`。

---

## 业务服务（`services`）与共享数据库规则

```yaml
services:
  order:
    path: ./order                         # 必填，服务目录（相对工作区或绝对路径）
    repo: git@github.com:acme/order.git   # 可选，缺失时 stack sync 自动克隆
    branch: main                          # 可选，配合 repo
    route: /api/order                     # 简写：等价 { prefix: /api/order, stripPrefix: true }
    # route:                              # 完整对象写法（prefix 须以 / 开头且工作区内唯一）
    #   prefix: /api/order
    #   stripPrefix: false                # 默认 true；设为 false 保留前缀透传给后端
    configMode: etcd                      # local（默认）| etcd（需服务含 config-center 且开 infra.etcd）
    database: order_db                    # 可选，覆写该服务使用的数据库名
    ports:                                # 可选，固定回环端口；0 或省略自动分配并持久化
      http: 18081
      grpc: 13001
      ws: 14001
      health: 15001
    envFile: local/order.env              # 可选，工作区内相对路径，启动时注入环境变量
    goWork: true                          # 可选，默认 true；设为 false 可将依赖旧版共享库的存量服务隔离在工作区 go.work 之外（以 GOWORK=off 编译运行）
    overrideFile: local/order.override.yaml # 可选，深度合并覆盖服务 configs/config.yaml（优先级最高）
    image: { ... }                        # 可选，覆盖顶层 image 配置
    grpcClients:                          # 可选；开 etcd 时一般无需手写，直接 clients.Dial("<app>.<Service>")
      user:                               # 以下三字段互斥，只能填其一：
        target: user                      # 1) 同工作区服务别名（静态端口直连）
        # address: 127.0.0.1:19090        # 2) 固定 host:port
        # serviceName: user.UserService   # 3) etcd 注册服务名
```

### 数据库名优先级与共享库迁移提醒
- **库名优先级（高 → 低）**：`services.<alias>.database` > `infra.<driver>.database` > 服务自身 `configs/config.yaml` > 服务别名 `alias`。
- **多服务共享同一数据库**：`goairix stack check` 会检测同一共享库下是否多个服务同时开启自动迁移并输出 `shared_database_warnings`。建议仅保留一个主服务开启迁移，其余服务通过 `overrideFile` 设置 `database.migration.enabled: false`。

---

## 容器镜像构建（`image`）与参数优先级

### 顶层 `image` 与单服务/网关覆盖（`ServiceImageOverride`）
- 顶层 `image` 支持：`registry`、`format`、`tag`、`platforms`、`push`、`dockerfile`（默认 `Dockerfile`）、`builderImage`、`runtimeImage`、`alpineMirror`、`buildArgs`、`secrets`、`ssh`。
- `services.<alias>.image` 与 `gateway.image` 支持覆盖：`name`（显式仓库名，不含 tag 或含显式 tag）、`tag`、`dockerfile`、`platforms`、`builderImage`、`runtimeImage`、`alpineMirror`、`buildArgs`（合并覆盖）、`secrets`（按 `id` 合并覆盖）、`ssh`（按 `id` 合并覆盖）。

### 命名格式占位符（`image.format` / `--format`）
支持 `{registry}`、`{workspace}`、`{service}`、`{app}`、`{tag}`。未配置 `format` 时：
- 有 `registry` → `<registry>/<service>:<tag>`
- 无 `registry` 且在工作区 → `<workspace>-<service>:<tag>`
- 单服务独立构建 → `<service>:<tag>`

### 标签规则（`image.tag` / `--tag`）
- **字面量**：如 `latest`、`v1.3.0`。
- **内置预设**：`latest`、`datetime` / `timestamp`（`YYYYMMDDHHmmss`）、`date`（`YYYYMMDD`）、`unix`、`git-sha`（短哈希，无 Git 回退 `dev`）、`git-tag`（最近服务发布标签，自动跳过 `api/v*`，无标签回退 `git-sha`）、`git-branch`、`branch-sha`、`datetime-sha` / `timestamp-sha`。
- **自定义模板占位符**：`{datetime}`、`{timestamp}`、`{date}`、`{time}`、`{unix}`、`{git-sha}` / `{sha}`、`{git-tag}`、`{git-branch}` / `{branch}`、`{git-dirty}`（工作区脏时为 `-dirty`，否则空）、`{service}`、`{workspace}`、`{env:VAR}` / `{env:VAR:-default}`（未设且无默认值时报错）。
- **YAML 语法陷阱**：在 YAML 中以 `{` 开头的值**必须加双引号**，例如 `tag: "{branch}-{date}-{sha}{git-dirty}"`，否则会被 YAML 解析为 map 导致语法错误！
- 同一次 `goairix stack build` 批量构建的所有目标共享同一时间戳。

### 架构别名与多架构约束
- 平台简写：`host` / `local` → 当前宿主机 `linux/<GOARCH>`；`amd64` / `x86_64` → `linux/amd64`；`arm64` / `aarch64` → `linux/arm64`；`all` → `linux/amd64,linux/arm64`。
- **多架构约束**：超过 1 个平台时通过 `docker buildx build` 构建，**必须指定 `--push` 或 `--output <目录>`**（导出 OCI tar）。
- **BuildKit 鉴权**：配置 `secrets`/`ssh` 或传 `--secret`/`--ssh` 时自动切 `docker buildx build`（单架构附带 `--load`，自动注入 `DOCKER_BUILDKIT=1`）并展开 `~` 与相对路径。

### 构建参数优先级（从低到高）
1. 工作区 `image.{builderImage,runtimeImage,alpineMirror}`
2. 工作区 `image.buildArgs`
3. 服务/网关 `image.{builderImage,runtimeImage,alpineMirror}`
4. 服务/网关 `image.buildArgs`
5. 命令行 `--builder-image` / `--runtime-image` / `--alpine-mirror`
6. 命令行 `--build-arg K=V`

> 工作区 `goProxy`（或宿主机 `GOPROXY`）在未显式指定 `--build-arg GOPROXY=...` 时自动透传。旧版网关根目录无 `Dockerfile` 且未显式指定 `dockerfile` 时，自动回退 `deploy/docker/gateway.Dockerfile` 并同时注入 `GO_IMAGE` 与 `BUILDER_IMAGE`。

---

## 运行时行为：端口、配置合成与 `etcd` 增量合并

- **工作区运行目录 `.goairix/`（已加入 `.gitignore`，禁止手改）**：
  - `.goairix/ports.json`：自动分配的稳定端口持久化表（重启保持端口不变）。
  - `.goairix/run/<alias>.yaml`：由服务 `configs/config.yaml` + 工作区中间件/端口/发现配置 + 可选 `overrideFile` 深度合并生成的运行期基准配置。
  - `.goairix/pids.json`、`logs/`、`go.json`、`etcd-manager/admin-password`（启用 `etcd.ui: true` 时的初始管理员密码）。
- **`configMode: etcd` 非破坏性合并语义**：
  - 首次启动（etcd 无对应 Key）：将 `.goairix/run/<alias>.yaml` 写入 `<keyPrefix>/config/<alias>.yaml`。
  - 后续启动/重启：递归比对本地基准与 etcd 现有 YAML，**仅把本地新增且 etcd 中尚不存在的键补齐到 etcd，绝不覆盖在 etcd / etcd-manager 中已修改的既有值**。
  - 需要把某个配置项恢复为本地默认值时，先在 etcd 中删除对应 Key（或执行 `goairix stack down --clean` 清空本地底座）再重启。
