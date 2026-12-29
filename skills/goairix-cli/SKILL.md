---
name: goairix-cli
description: Expert guide for using `goairix` CLI to scaffold, extend, verify, run, debug, upgrade, and build Goairix Go microservices (DDD business modules, components, gRPC Proto contracts, Wire/Buf generation, architecture checks, container images) and manage local multi-service workspaces (`goairix stack`, `goairix.stack.yaml`). Use this skill whenever working inside a directory containing `.goairix.yaml` or `goairix.stack.yaml`, whenever the user mentions `goairix`, or whenever asked to create a Goairix service/workspace, add components (redis/database/grpc/mq/storage/gateway/etc.), scaffold a DDD module, add/release/sync gRPC Proto contracts, link services via `go.work`, run/restart/inspect local stack services or middlewares, debug in VS Code/GoLand, manage workspace Go SDK versions, run DDD/dependency checks, upgrade templates, or build single/multi-arch Docker/OCI images.
---

# Goairix CLI 操作指南（AI Agent 精通版）

## 1. 核心心智模型（先理解再行动）

`goairix` 面向两种仓库形态，两者可以独立存在，也可以嵌套协作：

1. **单服务仓库（根目录含 `.goairix.yaml`）**：
   - 采用严格 DDD 分层（`interfaces` → `application` → `domain` ← `infrastructure`，由 `internal/di/` 通过 Wire 装配）。
   - 组件组合与模板锁（`version` / `sha256` / `app_commit`）记录在 `.goairix.yaml` 中，支持基于三方合并的安全 `add` 与 `upgrade`。
   - 启用 `grpc-server` 时包含独立的 `api/` 子模块（`api/go.mod`），通过 `api/vX.Y.Z` Git 标签独立发版。
2. **多微服务本地工作区（根目录含 `goairix.stack.yaml`，`schemaVersion: 2`）**：
   - **本机原生运行**：托管网关与业务服务直接在本机编译并绑定 `127.0.0.1` 自动分配的稳定端口（纯静态联调**无需 Docker**）；仅在 `infra` 中开启本地单节点容器中间件（`etcd`/`postgres`/`mysql`/`redis`/`rabbitmq`/`minio` 且 `external: false`）时才需要 Docker Compose。
   - **独立 Git 仓库**：即使业务服务位于工作区子目录下，工作区与每个业务服务仍是独立 Git 仓库，各自维护提交与标签。
   - **零 `replace` 跨服务联调**：跨服务调用通过工作区根目录自动维护的 `go.work` 解析本地 `api/`，**严禁**向业务服务的 `go.mod` 写入指向其他仓库的本地相对/绝对路径 `replace`（同仓库内 `./api` 允许）。

### Agent 第一步：用一条只读快照摸清全局

进入任何项目或工作区后，**优先执行 `goairix context --json`**（不要零散拼接 5-6 条查询命令）：
- `mode == "workspace"`：一次拿到所有服务状态、PID、端口、HTTP 路由、gRPC 调用边、各服务组件、Proto 契约版本、依赖漂移、Go 工具链与告警；随后读工作区根目录 `AGENTS.md` 了解团队约定。
- `mode == "service"`：一次拿到组件清单、模板新鲜度、DDD/replace 违规、Proto 状态与上层 `workspace_root`；改业务代码前必读当前服务内的 `AGENTS.md`。
- `mode == "empty"`：当前目录既非服务也非工作区（若 `workspace_root` 非空，说明你在工作区的普通子目录中）。

---

## 2. 非交互安全红线与高频踩坑速避

### 禁止在无 TTY 工具调用中前台运行阻塞命令
以下交互/常驻命令会挂起工具调用或破坏非 TTY 输出，**禁止直接前台运行**；改用右侧安全替代方案：

| 禁止前台直接执行 | 为什么危险 | Agent 安全替代方案 |
| --- | --- | --- |
| `goairix stack dash` | 全屏 TUI，等待按键 `q` | `goairix context --json` / `goairix stack status --json` / `goairix stack routes --json` |
| `goairix stack web` | 前台 HTTP 服务器，需 Ctrl+C | `goairix stack open --no-browser` + 上述 `--json` 命令 |
| `goairix stack up --watch` | 文件监听常驻进程 | `goairix stack up`（**不带 `--watch` 会后台拉起服务并立即返回，安全！**）+ 改动后 `goairix stack restart <别名>` |
| `goairix stack logs -f` / `--follow` | 持续阻塞流式输出 | `goairix stack logs [目标] --tail 100`（可加 `--since 5m --timestamps`） |
| `goairix stack shell ...` | 交互式 psql/mysql/redis-cli | `goairix stack env <别名> --format json` 获取连接信息后用非交互客户端 |
| `goairix dev` | 默认监听文件并阻塞 | 仅验证编译/测试用 `make test` / `goairix check`；如确需前台单次运行须带 `--no-watch` 并作后台任务管理 |

### 高频语法与机制陷阱（务必牢记）
1. **组件分隔符不同**：`goairix new --components` 与 `goairix stack service new --components` 用**逗号分隔**（`http,redis,database`）；而 `goairix add` 用**空格分隔**（`goairix add health redis`）。传 `goairix add health,redis` 会报错未知组件。
2. **先 `--dry-run` 再落地**：所有写操作（`new`、`add`、`upgrade`、`module add`、`proto new`、`proto release`、`build`、`stack service add|new`、`stack upgrade`、`stack deps sync`、`stack proto sync`、`stack build`）均支持 `--dry-run`；全 CLI 布尔参数统一支持 `--flag` / `--flag=true` / `--flag=false`。
3. **`check` / `doctor` 失败仍会输出完整 JSON**：发现违规或缺失工具时进程退出码为 `1`，但 stdout 仍是合法 JSON，直接解析字段即可定位根因。
4. **不要手改自动生成物**：`go.work`、`.goairix/`、`internal/di/wire_gen.go`、`api/generated/`、`AGENTS.md` 中的 `<!-- goairix:topology:start -->` 区块均由 CLI/生成器维护。
5. **非交互创建必填项**：在无 TTY 下，`goairix new <name>` 必须传 `--go-module`；`goairix stack service new <name>` 在工作区未配置 `goModulePrefix` 时必须传 `--go-module`。
6. **`GOWORK` 隔离**：独立验证单服务或 `cli` 自身测试时注意上层可能存在 `go.work`（必要时传 `GOWORK=off`）；但在工作区联调未发布的跨服务 `api/` 时必须保留工作区 `go.work`（用 `goairix stack test <别名>` 会自动处理工具链与 `go.work`）。
7. **禁止跨仓库 `go.mod replace`**：`goairix check` 与 `pre-commit` 会拦截 `go.mod` 中指向 `..` 或绝对路径的 `replace`；本地跨服务联调一律用 `goairix stack link <调用方> <提供方>`。
8. **`configMode: etcd` 不会覆盖已有值**：启动/重启时仅增量补齐本地新增且 etcd 不存在的 Key，已修改的 etcd 值会被保留；如需重置为本地配置，需先删除 etcd 中对应 Key 再 `stack restart`。
9. **中文提示与 JSON 稳定性**：需要中文人类输出时加 `--lang=zh` 或 `GOAIRIX_LANG=zh`，不会改变任何 `--json` 字段名。

---

## 3. 任务路由与按需查阅参考

先看下表决定走哪个剧本；需要精确参数表、YAML 全字段、组件依赖或 JSON 字段时，再按需阅读对应 `references/` 文档（相对本技能目录）：

| 用户意图 | 对应剧本 | 深度参考文档 |
| --- | --- | --- |
| 创建独立服务 / 初始化工作区 / 增删登记服务 / 启用网关 | 剧本 A | [references/commands.md](references/commands.md)、[references/stack-schema.md](references/stack-schema.md) |
| 新增 DDD 业务模块（含仓储、DI、协议挂载） | 剧本 B | [references/components-ddd.md](references/components-ddd.md) |
| 新增 Proto 契约、跨服务 gRPC 联调、契约发版与同步 | 剧本 C | [references/components-ddd.md](references/components-ddd.md)、[references/commands.md](references/commands.md) |
| 给已有服务追加组件或启用本地/外部中间件 | 剧本 D | [references/components-ddd.md](references/components-ddd.md)、[references/stack-schema.md](references/stack-schema.md) |
| 启动工作区、查日志/路由/环境变量、IDE 断点调试、排错 | 剧本 E | [references/json-contracts.md](references/json-contracts.md)、[references/stack-schema.md](references/stack-schema.md) |
| 管理工作区 Go SDK 版本、拉齐多仓库源码 | 剧本 F | [references/commands.md](references/commands.md) |
| 安全升级服务模板、对齐 `goairix/*` 依赖、内网镜像 | 剧本 G | [references/commands.md](references/commands.md)、[references/json-contracts.md](references/json-contracts.md) |
| 构建单服务或工作区容器镜像（多架构/私有基础镜像/私有依赖） | 剧本 H | [references/stack-schema.md](references/stack-schema.md)、[references/commands.md](references/commands.md) |

---

## 4. 端到端标准剧本（Playbooks）

### 剧本 A：创建独立服务、初始化工作区或纳管服务
- **独立服务**（在父目录执行；省略 `--components` 等同 `base` 即 `http,health`；`full` 选中全部 13 个组件）：
  ```sh
  goairix new greeter --go-module example.com/team/greeter --components http,health --dry-run
  goairix new greeter --go-module example.com/team/greeter --components http,health
  ```
  自动执行 `git init -b main`、安装 hooks、并在检测到 Git 身份时完成首次干净提交。
- **初始化多微服务工作区**（在父目录执行，生成 `schemaVersion: 2` 清单、工作区 `AGENTS.md`/`GEMINI.md`/`CLAUDE.md` 与本技能）：
  ```sh
  goairix stack init shop --go-module-prefix example.com/team --go-proxy https://goproxy.cn,direct --infra etcd,postgres,redis,rabbitmq
  ```
  后续在工作区根目录按需启用/移除网关：`goairix stack gateway add [--route-prefix /v1]` / `goairix stack gateway remove`（不设前缀传 `--route-prefix -`）。
- **在工作区新建供团队检出的服务**（先预览再创建）：
  - 预览：`goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run`
  - 创建：去掉 `--dry-run` 执行，自动建仓、首次提交、写入 `goairix.stack.yaml`、同步 `go.work` 与 `AGENTS.md` 拓扑。
- **纳管已有外部服务 / 存量 Goairix 风格服务 / 移除登记**：
  - 存量服务认领（尚无 `.goairix.yaml` 的早期演进服务，在服务目录执行）：`goairix adopt --dry-run --json` → `goairix adopt [--skill]`（生成 `mode: adopted` 的 `.goairix.yaml`，支持 `stack`/`check`/`context`/`gen`/`test`/`lint`/`build`，不执行 `add`/`upgrade` 三方模板合并）
  - 登记到工作区：`goairix stack service add ../greeter --as greeter --dry-run` → 去掉 `--dry-run`
  - 移除登记（**保留本地源码目录**）：`goairix stack service remove greeter`

### 剧本 B：在已有服务中新增 DDD 业务模块
1. 在服务根目录预览并生成（名称须为小写 Go 包名 `^[a-z][a-z0-9]*$`，避开保留名）：
   ```sh
   goairix module add billing --dry-run
   goairix module add billing
   ```
   - 启用 `database` 时自动生成领域仓储接口 + 持久化实体 + SQL 仓储实现并注入应用服务；未启用 `database` 时可传 `--with-repo` 生成内存仓储桩。
   - 自动将 `modules.BillingModuleSet` 注入 `internal/di/module.go` 并尝试运行 `wire`（跳过可加 `--no-wire`）。
2. **完成入口挂载（`module add` 刻意不自动改路由/迁移，Agent 必须手动补齐）**：
   - HTTP：在 `internal/interfaces/http/register.go` 注册 `BillingHandler`，在 `internal/interfaces/http/router/router.go` 挂载路由。
   - gRPC：先 `goairix proto new billing`，在服务实现嵌入 `UnimplementedBillingServiceServer`，并在 `internal/interfaces/grpc/grpc.go` 的 `Bind()` 绑定且 `return RegisterMetadata()`。
   - Database：在 `internal/infrastructure/migration/migration.go` 为新表注册迁移。
   - WebSocket / MQ：分别挂载到 `internal/interfaces/websocket/` 或事件消费者注册表。
3. 改动 DI / 构造函数后执行 `goairix gen`（统一执行 Buf Proto + Wire）。
4. 验证闭环：`goairix check --json`（零 DDD 违规、零跨仓库 `replace`）→ `make test`（同时测试主模块与 `api/` 契约模块）。

### 剧本 C：跨服务 gRPC 契约开发、本地零配置联调与发版
1. **提供方创建契约**（需已启用 `grpc-server`，否则先 `goairix add grpc-server`）：
   ```sh
   goairix proto new invoice --dry-run
   goairix proto new invoice
   ```
   编辑 `api/proto/invoice/v1/<前缀>_invoice.proto` 后，在工作区执行 `goairix stack gen <提供方别名>`（或在服务目录执行 `goairix gen`）。
2. **工作区本地关联契约**：
   ```sh
   goairix stack link <调用方> <提供方>          # 通过工作区 go.work 解析本地 api/，绝不写跨仓库 replace
   goairix stack link <调用方> <提供方> --static # 仅在未启用 etcd 需静态直连时添加
   ```
   查看全部关联：`goairix stack link`；解除：`goairix stack link <调用方> <提供方> --unlink`。
3. **业务代码调用**：开启本地 `etcd` 时直接 `clients.Dial("<提供方app名>.<Service>")` 零配置服务发现并复用 `rpc.Client`，无需在 `goairix.stack.yaml` 手写 `grpcClients`。
4. **提测/发版闭环**：
   - 提交提供方 `api/` 下所有改动（`proto release` 要求 `api/` 干净）。
   - 提供方根目录：`goairix proto status --json` → `goairix proto release --dry-run` → `goairix proto release [patch|minor|major|vX.Y.Z]`（自动执行 `buf lint` + `buf breaking` 并打附注标签 `api/vX.Y.Z`，首次默认 `v0.1.0`，之后默认 `patch`；确认需要破坏性变更时升级 `major` 或显式 `--skip-breaking`）。
   - 推送标签后，在工作区根目录：`goairix stack proto status --json` → `goairix stack proto sync --dry-run` → `goairix stack proto sync` 将所有调用方 `go.mod` 对齐到正式版本标签。

### 剧本 D：为已有服务追加组件或接入本地中间件
1. 在服务根目录预览（**组件名空格分隔**）：
   ```sh
   goairix add health redis --dry-run
   goairix add health redis
   ```
   基于 `.goairix.yaml` 模板锁执行三方安全合并；若当前服务通过上层工作区 `go.work` 引用了未发布对端 `api/`，`goairix add` 会自动临时隔离，绝不污染服务 `go.mod`。
2. 核对输出列出的新增 `configs/config.yaml` 配置键。
3. 若工作区开启了本地中间件（`infra.{postgres,mysql,redis,rabbitmq,minio}`），执行 `goairix stack up` 或 `goairix stack restart <别名>` 即可自动建库并注入连接配置（详见 [references/stack-schema.md](references/stack-schema.md)）。

### 剧本 E：本地运行、IDE 断点调试与异常排查
1. **启动与秒级重载**：
   - 启动全工作区（非阻塞）：`goairix stack up`（支持只启指定服务 `goairix stack up user order` 或跳过某服务 `goairix stack up --exclude order`）。
   - 改动代码/配置后秒级热重启单个目标（编译失败自动保留旧进程）：`goairix stack restart <别名|gateway>`。
   - 停止：`goairix stack down`（加 `--clean` 同时清空本地容器数据卷与 `.goairix/` 缓存）。
2. **四步快查异常**：
   1. `goairix context --json`：看 `warnings`、哪些服务 `running/ready` 为 `false`、端口与路由映射。
   2. `goairix doctor --json`：排查 Go / Git / wire / golangci-lint / shadow / buf / Docker（含 `docker compose` 与 daemon）缺失或版本过低。
   3. `goairix stack logs <服务别名|gateway|etcd|postgres|redis|rabbitmq|minio> --tail 100`（不传目标看聚合日志）。
   4. `goairix stack env <别名|gateway> --format json`：核对实际合成配置路径（`.goairix/run/<alias>.yaml`）、启动参数与注入环境变量；查控制台 URL 与账号用 `goairix stack open --no-browser`。
3. **IDE 断点调试**：
   ```sh
   goairix stack ide goland        # 或 vscode / all；人工终端可加 --open 自动拉起 IDE
   goairix stack up --exclude order
   ```
   IDE 启动后 `goairix stack status` 会自动识别为 `external/IDE`，经由网关的请求直接命中断点。

### 剧本 F：工作区 Go 工具链与多仓库同步
- 首次检出工作区或修改 `goairix.stack.yaml` 后拉齐缺失仓库、同步 `go.work`、刷新 `AGENTS.md` 拓扑与 Go 工具链：`goairix stack sync`（跳过 Go 工具链检查加 `--no-go`）。
- 统一管理工作区 Go SDK（最低 `go1.26.11`，私有 SDK 位于 `.go/`，单服务绑定在 Git 忽略的 `.goairix.local.mk`）：
  - 查当前状态/可用 SDK：`goairix stack go status --json`、`goairix stack go list --json`
  - 切换 SDK：`goairix stack go use <版本号|stack|system|本机GOROOT路径>`
  - 预装私有 SDK：`goairix stack go install [版本号]`
  - 导出环境变量：`goairix stack go env --format json`（或 `shell` / `env`）
  - 清理闲置私有 SDK：`goairix stack go clean [--all]`

### 剧本 G：模板安全升级、依赖对齐与内网镜像
1. 单服务三方安全升级：`goairix upgrade --dry-run` → `goairix upgrade --yes`（直接运行也会先全量只读预检，有冲突直接中止不写文件；交互终端需二次确认，非交互/脚本需传 `--yes` 或 `-y`）。
2. 工作区批量升级与对齐 `github.com/goairix/*` 版本：
   ```sh
   goairix stack check --json
   goairix stack upgrade --dry-run && goairix stack upgrade --yes
   goairix stack deps sync --dry-run && goairix stack deps sync
   ```
3. **内网/离线历史模板包**：无法直连 GitHub Releases 时，设置 `GOAIRIX_TEMPLATE_BASE_URL` 指向内部镜像基址（支持 `https://` 或本机 `http://127.0.0.1` / `http://localhost` / `http://[::1]`，按 `<base>/<version>/goairix-templates.zip` 拉取并严格校验 `.goairix.yaml` 的 `sha256`）。
4. **同步最新 AI 技能**：`goairix skill install --update`（可用 `--dir <目录>` 指定目标）。

### 剧本 H：容器镜像构建（单架构 / 多架构 / 私有仓库）
1. **单服务构建**（默认 `linux/<GOARCH>` 并加载到本地 Docker）：
   ```sh
   goairix build --dry-run --json
   goairix build --tag git-sha --registry harbor.corp.internal/team
   ```
2. **工作区批量或按目标构建**（目标支持服务别名与 `gateway`，同批次共用同一时间戳）：
   ```sh
   goairix stack build [别名|gateway...] --dry-run --json
   goairix stack build [目标...]
   ```
3. **多架构与导出/推送**：`--platform` 支持 `amd64`/`arm64`/`all`/`host` 或 `linux/amd64,linux/arm64`；**多架构必须配合 `--push` 或 `--output <目录>`**（无法 `--load` 到本地 Docker）。
4. **私有基础镜像与私有 Go 模块鉴权**：
   - 临时覆盖：`--builder-image <镜像>`、`--runtime-image <镜像>`、`--alpine-mirror <镜像源>`（自动注入 `BUILDER_IMAGE` / `RUNTIME_IMAGE` / `ALPINE_MIRROR`；旧版网关无根目录 `Dockerfile` 时自动回退 `deploy/docker/gateway.Dockerfile` 并兼容注入 `GO_IMAGE`）。
   - 私有依赖：`--secret id=netrc,src=~/.netrc` 或 `--ssh default`（或配置在 `goairix.stack.yaml` 的 `image.secrets` / `image.ssh`），CLI 自动走 `docker buildx build` 并展开 `~` 与相对路径，镜像内零密钥残留。
   - 缺少 `Dockerfile`：先 `goairix upgrade --dry-run` → `goairix upgrade`，或用 `--file <路径>` 指定。

---

## 5. 深度参考手册（按需查阅）

- [references/commands.md](references/commands.md)：全部命令与子命令、选项、工作目录要求与环境变量完整手册
- [references/stack-schema.md](references/stack-schema.md)：`goairix.stack.yaml`（`schemaVersion: 2`）全字段约束、中间件/网关/镜像配置与 `etcd` 合并语义
- [references/components-ddd.md](references/components-ddd.md)：13 个组件与别名依赖图、`module add` / `proto` 生成清单与 `goairix check` DDD AST 红线
- [references/json-contracts.md](references/json-contracts.md)：16 个 `--json` 输出契约字段速查、退出码与常见故障定位决策表
