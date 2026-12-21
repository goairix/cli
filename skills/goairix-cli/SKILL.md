---
name: goairix-cli
description: 用 goairix CLI 创建或扩展 Go 服务（DDD 模块、组件、Proto 契约、模板升级、容器镜像构建），或管理本地多微服务开发工作区（stack）。适用于一次获取上下文快照、零配置 gRPC 联调、架构红线体检、本机原生启动、单/多架构镜像构建与排查。
---

# 使用 Goairix CLI（AI Agent 操作指南）

## 0. Agent 首步与非交互安全守则

1. **先跑上下文快照，再决定改动**：
   - 在任何目录先执行 `goairix context --json`：
     - 若 `mode == "workspace"`：一次拿到全部服务运行状态、端口、HTTP 路由、gRPC 调用边、已启用组件、Proto 契约状态、依赖漂移与架构告警；同时阅读工作区根目录 `AGENTS.md` 了解团队约定。
     - 若 `mode == "service"`：一次拿到当前服务的组件清单、模板新鲜度、DDD/replace 违规、Proto 状态及上层 `workspace_root`；修改业务代码前必读当前服务目录内的 `AGENTS.md`（DDD 分层与编码规范）。
   - 即使服务位于工作区子目录，工作区与每个服务仍是独立 Git 仓库。
2. **禁止在无 TTY 工具调用中运行阻塞/全屏交互命令**：
   - **禁止直接前台执行**：`goairix stack dash`、`goairix stack web`、`goairix stack up --watch`、`goairix stack logs -f`、`goairix stack shell`、`goairix dev`（除非带 `--no-watch` 且按后台进程管理）。
   - **安全替代方案**：
     - 查全局/状态/路由/体检：`goairix context --json`、`goairix stack status --json`、`goairix stack routes --json`、`goairix stack check --json`
     - 看日志：`goairix stack logs <服务别名|gateway|etcd|postgres|redis|rabbitmq|minio> --tail 100`
     - 查控制台 URL 与账号：`goairix stack open --no-browser`
     - 查启动环境变量与端口：`goairix stack env <别名|gateway> --format json`
3. **先 `--dry-run` 预览再落地**：`new`、`add`、`upgrade`、`module add`、`proto new`、`proto release`、`build`、`stack service add|new`、`stack upgrade`、`stack deps sync`、`stack proto sync`、`stack build` 均支持 `--dry-run`（全部布尔选项统一支持 `--flag=true|false`）。
4. **禁止手改自动生成物**：`go.work`、`.goairix/`、`internal/di/wire_gen.go`、`api/generated/`、`AGENTS.md` 中的 `goairix:topology` 标记块均由 CLI / 代码生成器维护。
5. **版本与语言**：用 `goairix version --json` 核对 CLI 与内置模板版本，用 `goairix doctor --json` 诊断 Go / Git / wire / lint / buf / Docker；中文输出加 `--lang=zh` 或 `GOAIRIX_LANG=zh`（不改变 `--json` 字段名）。

---

## 1. 高频任务标准剧本（Playbooks）

### 剧本 A：在已有服务中新增 DDD 业务模块
1. 在服务根目录预览并生成骨架：`goairix module add billing --dry-run` → `goairix module add billing`（启用 `database` 时自动生成仓储接口、实体与 SQL 仓储实现；未启用 `database` 时可加 `--with-repo` 生成内存桩，并自动注册到 `internal/di/module.go` 与运行 `wire`）。
2. 按服务内 `AGENTS.md` 实现领域规则、应用用例与接口适配器。
3. 改动 DI / 构造函数后执行 `goairix gen`（先 Buf Proto 后 Wire）。
4. 验证闭环：`goairix check --json`（零 DDD 违规、零跨仓库 `replace`）→ `make test`（同时覆盖主模块与 `api/` 契约模块）。

### 剧本 B：新增跨服务 gRPC 调用与 Proto 契约发版
1. 在提供方服务（需启用 `grpc-server`）创建契约：`goairix proto new invoice --dry-run` → `goairix proto new invoice`，编辑 `.proto` 后执行 `goairix stack gen <提供方别名>`。
2. 在工作区根目录关联契约：`goairix stack link <调用方> <提供方>`（自动通过工作区根目录 `go.work` 解析本地 `api/`，**绝不向服务 `go.mod` 写相对路径 `replace`**；仅在无 etcd 静态直连模式时传 `--static`）。
3. 业务代码调用：开启本地 `etcd` 时直接 `clients.Dial("<提供方app名>.<Service>")` 零配置发现并复用 `rpc.ClientPool`。
4. 提测/发版前：在提供方根目录运行 `goairix proto status --json` 与 `goairix proto release`（自动检查工作区干净、`buf lint`、`buf breaking` 并打 `api/vX.Y.Z` 标签），再在工作区根目录执行 `goairix stack proto sync --dry-run` → `goairix stack proto sync` 将调用方 `go.mod` 对齐到正式版本标签。

### 剧本 C：为已有服务追加组件或中间件
1. 在服务根目录预览：`goairix add health redis --dry-run`（组件名用空格分隔；若该服务已通过工作区 `go.work` 关联未发布对端 `api/`，`goairix add` 会自动隔离处理，不污染服务 `go.mod`）。
2. 确认无冲突后执行 `goairix add health redis`（基于 `.goairix.yaml` 模板锁执行三方安全合并）。
3. 按输出提示核对 `configs/config.yaml` 新增配置项；若工作区启用了本地中间件（`infra.{postgres,mysql,redis,rabbitmq,minio}`），直接执行 `goairix stack up` 或 `goairix stack restart <别名>` 即可自动建库并注入连接配置。

### 剧本 D：本地联调异常快速排查
1. 运行 `goairix context --json` 一次性查看 `warnings`、哪些进程未就绪、端口与路由映射。
2. 若环境依赖疑似缺失，运行 `goairix doctor --json` 检查 Go / Git / wire / buf / Docker。
3. 拉取目标最近日志：`goairix stack logs <服务别名|gateway|中间件名> --tail 100`。
4. 核对运行时合成配置路径与环境变量：`goairix stack env <别名|gateway> --format json`。
5. 修改本地配置或代码后秒级重载单个目标：`goairix stack restart <别名|gateway>`（启用 `configMode: etcd` 时：首次无 Key 按本地基准初始化，后续仅增量补齐本地新增配置项，不覆盖 etcd 已有值）。

### 剧本 E：模板升级与内网/离线镜像
1. 单服务安全三方升级：`goairix upgrade --dry-run` → `goairix upgrade`；工作区批量升级：`goairix stack upgrade --dry-run` → `goairix stack upgrade`；对齐工作区 `goairix/*` 版本：`goairix stack deps sync --dry-run` → `goairix stack deps sync`。
2. 内网或受限网络环境无法直连 GitHub Releases 下载历史模板包时，设置环境变量 `GOAIRIX_TEMPLATE_BASE_URL` 指向内部镜像（支持 `https://`、`http://127.0.0.1`、`http://localhost` 或 `file://` 本地目录），CLI 仍会严格校验 `.goairix.yaml` 记录的 `sha256` 指纹。

### 剧本 F：构建容器镜像与私有仓库基础镜像
1. **单服务构建**：先用 `goairix build --dry-run --json` 校验目标镜像名、架构、基础镜像参数与完整 `docker` 命令，再执行 `goairix build`（默认本机架构并加载到本地 Docker；多架构如 `--platform linux/amd64,linux/arm64` 或 `--platform all` 必须配合 `--push` 或 `--output <目录>`）。
2. **工作区批量或按服务构建**：在 `goairix.stack.yaml` 的顶层 `image`（或 `services.<alias>.image` / `gateway.image`）配置 `registry`、`format`、`tag`（支持字面量、预设 `datetime`/`datetime-sha`/`timestamp`/`date`/`unix`/`git-sha`/`git-tag`/`git-branch`/`branch-sha`/`timestamp-sha`，或模板如 `dev-{datetime}`、`"{branch}-{date}-{sha}{git-dirty}"`、`ci-{env:BUILD_NUMBER:-local}`；同批次多服务共用同一时间戳）、`platforms`、`builderImage`、`runtimeImage`、`alpineMirror` 与 `buildArgs`；预览并构建：`goairix stack build [服务别名|gateway...] --dry-run --json` → `goairix stack build [目标...]`。
3. **私有仓库基础镜像与私有依赖鉴权**：临时替换构建/运行基础镜像或 Alpine 软件源时传 `--builder-image <镜像>`、`--runtime-image <镜像>`、`--alpine-mirror <镜像源>`（自动注入 `BUILDER_IMAGE` / `RUNTIME_IMAGE` / `ALPINE_MIRROR`，旧版网关自动回退 `deploy/docker/gateway.Dockerfile` 并兼容注入 `GO_IMAGE`）；构建需拉取私有 Go 模块时通过 `image.secrets` / `image.ssh`（或 `--secret id=netrc,src=~/.netrc` / `--ssh default`）透传 BuildKit 密钥，CLI 会自动展开 `~` 与相对路径并走 `docker buildx build`。
4. **已有旧服务缺少 Dockerfile**：若报错缺少 `Dockerfile`，先运行 `goairix upgrade --dry-run` → `goairix upgrade` 同步最新模板，或通过 `--file <路径>` 指定自定义 Dockerfile。

---

## 2. 创建服务与多微服务工作区（Stack）命令速查

- **创建独立服务**：从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`（省略 `--components` 等同 `base` 即 `http,health`；`full` 选中全部组件）。新建服务自动初始化 Git 仓库、安装 hooks，并在检测到 Git 身份时自动完成干净的首次提交。
- **初始化工作区**：从父目录运行 `goairix stack init shop --go-module-prefix example.com/team --go-proxy https://goproxy.cn,direct --infra etcd,postgres,redis,rabbitmq`（`schemaVersion: 2`），自动生成 `goairix.stack.yaml`、工作区级 `AGENTS.md` / `GEMINI.md` / `CLAUDE.md` 与本技能。

| 在工作区根目录要做的事 | 命令 |
| --- | --- |
| 一次获取工作区全局只读上下文（推荐 Agent 优先调用） | `goairix context --json` 或 `goairix stack context --json` |
| 查看、安装或切换工作区 Go SDK | `goairix stack go status --json`、`goairix stack go list --json`、`goairix stack go use <版本\|路径>` |
| 在已有工作区启用或移除托管网关 | `goairix stack gateway add [--route-prefix /v1]`、`goairix stack gateway remove` |
| 复用本机已检出的外部服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在工作区中创建供团队检出的服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run` |
| 从清单移除服务登记（保留源码） | `goairix stack service remove catalog` |
| 拉齐缺失仓库、更新 `go.work` 与 `AGENTS.md` 拓扑 | `goairix stack sync` |
| 启动、重启、查状态/路由、看日志、停止与清理 | `goairix stack up`、`goairix stack restart <目标>`、`goairix stack status\|routes --json`、`goairix stack logs <目标> --tail 100`、`goairix stack down [--clean]` |
| IDE 断点调试配置与运行环境变量 | `goairix stack ide <vscode\|goland\|all> [--open]`、`goairix stack env <别名\|gateway> --format json` |
| 查看控制台地址与默认凭证 | `goairix stack open --no-browser` |
| 跨服务 `api` 契约关联/解绑与 Proto 版本同步 | `goairix stack link [<调用方> <目标服务>] [--static] [--unlink]`、`goairix stack proto status --json`、`goairix stack proto sync [--dry-run]` |
| 跨服务批量测试、Lint、代码生成、体检、升级与依赖对齐 | `goairix stack test\|lint\|gen [别名...]`、`goairix stack check --json`、`goairix stack upgrade [--dry-run]`、`goairix stack deps sync [--dry-run]` |
| 构建单服务或工作区容器镜像（支持多架构与私有基础镜像） | `goairix build [--tag] [--platform] [--builder-image] [--runtime-image] [--alpine-mirror] [--push] [--output] [--dry-run] [--json]`、`goairix stack build [别名\|gateway...] [--platform] [--dry-run] [--json]` |

- **本机原生运行与可选单节点中间件**：托管网关与业务服务均在本机编译运行并绑定 `127.0.0.1` 自动分配的稳定端口（纯静态联调无需 Docker）。`infra` 下按需开启 `etcd`（可选 `ui: true`）、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`（均支持自定义 `image`、`port` 及 `external: true` 连接外部实例；PostgreSQL / MySQL 自动按服务名建库并注入连接配置）。
- **人工交互控制台**：开发者在交互式终端中可使用 `goairix stack web`（内置本地 Web 管理台，含启停/实时 SSE 日志/拓扑图/中间件/巡检）、`goairix stack dash`（全屏分栏 TUI，支持 `/` 搜索、`E` 仅看错误、`r`/`u`/`x` 启停、`w` 折行、`v` 分页器）或 `goairix stack up --watch`（热重载控制台）。

已有目录用 `goairix skill install` 安装本技能，升级可用 `goairix skill install --update`。完整手册见 [docs/user-guide.md](https://github.com/goairix/cli/blob/main/docs/user-guide.md)，JSON 契约见 [docs/compatibility.md](https://github.com/goairix/cli/blob/main/docs/compatibility.md)。
