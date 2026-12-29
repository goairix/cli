# Changelog

本项目遵循 [Semantic Versioning 2.0.0](https://semver.org/)，版本兼容承诺见 [docs/compatibility.md](docs/compatibility.md)。

## [v1.6.0] - 2026-12-29

### Added
- **将工作区托管网关 `gateway` 纳入 `goairix stack upgrade` 升级体系**：
  - `goairix stack upgrade` 默认覆盖全部已登记服务与已启用的托管 `gateway`，并支持 `goairix stack upgrade gateway` 单独升级及 Shell Tab 补全；
  - 已包含目标上游提交（`v1.0.0` / `d3715b8`）时纯离线返回最新状态；线性历史自动 `git merge --ff-only` 快进升级，私有定制 Fork 通过内存级 `git merge-tree --write-tree` 预演三方合并（零冲突自动合并，有冲突列出文件清单与手动合并指引且绝不污染工作区）；
  - 合并后自动执行 `go build ./...` 校验（自动对齐工作区 Go SDK、代理及 `go.work` 契约依赖），编译失败自动 `git reset --hard` 回滚；内置独立仓库根校验、进行中 Git 操作拦截、浅克隆提示及确认期 TOCTOU 防护。
- **为 `goairix upgrade` 与 `goairix stack upgrade` 增加全量只读预检与二次确认门禁**：
  - 即使不带 `--dry-run` 直接执行升级，也先对全部选中服务与托管网关完成只读预检并输出完整报告；任一目标预检失败即中止且零文件修改，同时提示其余预检通过目标的单独升级命令；
  - 预检全部通过后，交互终端默认弹出二次确认（默认选“否”，防止误按回车）；非交互终端（CI / 脚本 / AI Agent）不阻塞等待输入，须显式传入 `--yes` / `-y` 方可执行写入。

## [v1.5.2] - 2026-12-29

### Fixed
- **修复 `goairix upgrade` / `goairix stack upgrade` 迁移 `grpc.go` 时的泛型类型推断报错**：自动迁移 `srv.Bind(impl, pkg.RegisterFooServer)` 为 `rpc.RegisterService` 时，显式生成接口类型参数（如 `rpc.RegisterService[authv1.AuthServiceServer](...)`），避免传入具体实现指针 `*service.AuthService` 时 Go 泛型无法自动放宽至接口类型导致编译失败。
- **自动迁移存量测试与自定义文件中的 `rpc/config` 与 `rpc.NewLocalServer`**：升级至 `rpc v1+` 时扫描 `cmd/`、`internal/`、`pkg/` 下的用户 `.go` 文件（含 `*_test.go`），自动移除已废弃的 `github.com/goairix/rpc/config` 导入，将 `rpc.LocalServer` 替换为 `rpc.Server`，并将 `rpc.NewLocalServer(nil / &ServerConfig{ServiceAddr, ServiceReflection})` 迁移为 `rpc.NewServer(rpc.WithAddress(...), rpc.WithReflection(...))` 及无冲突错误检查，无需用户手动修改 `grpc_test.go` 等文件。

## [v1.5.1] - 2026-12-29

### Fixed
- **增强 `goairix upgrade` / `goairix stack upgrade` 对存量业务项目的自动迁移能力**：
  - `internal/infrastructure/migration/migration.go` 合并回退扩展为同时兼容自定义的 `Migrate()` 与 `Seed()`（如自定义空步骤保护或种子逻辑），自动保留自定义实现并补齐 `withMigrationLock`、`migrationLockName` 与迁移锁依赖；
  - `internal/interfaces/grpc/grpc.go` 自动迁移升级为 AST 递归遍历 `Bind` 方法体，支持嵌套条件语句内的 `srv.Bind(...)`、`make([]metadata.ServiceRegisterMetadata, ...)`、`append(..., svc.RegisterMetadata())` 以及匿名 `rpc.LocalServer` 参数；
  - `internal/interfaces/grpc/service/*.go` 自动迁移支持识别沿用旧版 `hello.go` 写法的 `Metadata()` 方法（读取 `meta.AppName`），自动将构造函数中的 `AppName` 提升为结构体字段 `appName string` 并改写方法内引用，彻底消除升级冲突。

## [v1.5.0] - 2026-12-29

### Added
- **全面对齐 `rpc` / `registry` / `gateway` `v1.0.0` GA 生态（对齐 `app@2a52095`）**：
  - 模板依赖升级至 `github.com/goairix/rpc v1.0.0`、`github.com/goairix/registry v1.0.0`（含 `backend/etcd`、`grpc`）、`github.com/goairix/gateway/sdk v1.0.0`（含 `sdk/etcd`）与 `go.etcd.io/etcd/client/v3 v3.7.5`；
  - 服务模板同步更新为 `rpc.RegisterService`、`rpc/naming.Instance`、`rpc.Client` 与 gRPC 停机自愈配置快照；工作区托管网关同步钉选至 `goairix/gateway v1.0.0` 并对齐段边界路由匹配与示例配置摘要校验。
- **内置应用生命周期管理 `lifecycle`、K8s 探针服务与零中断滚动摘流**：
  - `base` 模板新增纯标准库 `internal/infrastructure/pkg/lifecycle` 包（`Manager`、`ProbeServer`、`State`、`WithPGAdvisoryLock`、`ResolveEnvAdvertiseIP`、`ResolveServiceVersion`）；
  - `health` 组件升级为标准 HTTP 探针服务（`/startupz`、`/livez`、`/readyz`、`/health`、`/healthz` 与仅限本机的 `POST /-/drain`），`Dockerfile` 健康检查切至 `/readyz`，`cmd/app/app.go` 接入 `lifecycle.Manager` 分阶段摘流（支持 SSE 在途流响应不中断）；
  - `database` 组件的 `Migrate` / `Seed` 在 PostgreSQL 下自动接入独立连接的会话级 Advisory Lock 防止多副本迁移竞态；
  - `websocket` 组件新增 `Hub.Drain(ctx)` 优雅摘流：拒新握手（`503`）、等待在途消息处理完成、flush 待发队列、发送 RFC 6455 `1001 CloseGoingAway` 并在预算到期时兜底清理。
- **存量项目与业务模块平滑升级支持（`goairix upgrade` / `goairix stack upgrade`）**：
  - `PlanUpgrade` 自动将旧版 `goairix module add` 生成的 `internal/interfaces/grpc/service/*.go`（含自定义单测）及已自定义绑定多服务的 `internal/interfaces/grpc/grpc.go` 经 AST 校验迁移为 `rpc/naming` 与 `rpc.RegisterService`（自动处理 `naming` 标识符冲突别名，无法机械迁移的 `.AppName` 读取安全阻断并给出指引）；
  - 升级 `internal/infrastructure/migration/migration.go` 时支持保留用户自定义的 `Seed()` 同时补齐迁移锁与 `Migrate` 锁保护；
  - `goairix module add` 自动识别项目当前 `go.mod` / 模板锁的 `rpc` 主版本，向后兼容尚未升级的 `rpc v0.x` 存量项目。

### Fixed
- **修复升级移除旧依赖时 `go.mod` 合并触发的空指针崩溃**：`mergeModule` 在 `DropRequire` 后先调用 `Cleanup()` 再执行 `SetRequire()`，避免跨大版本升级丢弃旧依赖时触发 `modfile.(*Require).setVersion` panic。
- **修复无 `hello` 示例项目执行 `goairix add database` 残留孤立白盒测试的问题**：`PlanAdd` 在某个新包的所有非测试 `.go` 文件均走手动装配时，同步跳过该包的孤立白盒 `*_test.go`（如 `internal/infrastructure/migration/lock_test.go`）。

## [v1.4.0] - 2026-12-24

### Added
- **存量 Goairix 风格服务纳管（`goairix adopt` 与 `.goairix.yaml` `mode: adopted`）**：
  - 新增 `goairix adopt [--name <name>] [--components <list>] [--skill] [--force] [--dry-run] [--json]` 命令（完整接入中英双语帮助、Shell Tab 补全、内嵌 AI 技能文档与 JSON 契约锁），自动扫描既有服务的 `go.mod`、`configs/config.yaml` 与源码，推断启用组件并探测 `-config`、`CONFIG_CENTER_TYPE`（含 Viper `AutomaticEnv`）、Wire、DDD 目录、`Dockerfile` 与 `.golangci.yml` 能力，生成 `mode: adopted` 的 `.goairix.yaml`；
  - 严格保护标准托管项目：`mode: managed`（缺省）的渲染与校验保持字节级兼容，`goairix adopt` 即使传入 `--force` 亦拒绝覆盖已有 `managed` 项目；`goairix add` / `upgrade` / `module add` 明确拦截 `adopted` 项目，`goairix stack upgrade` 自动跳过 `adopted` 服务；
  - `goairix check` / `goairix stack check` 与 `goairix context` 全面兼容 `adopted` 服务：照常执行 DDD 分层红线、`go.mod` 跨仓库 `replace` 与跨服务依赖漂移巡检，且不再产生无意义的模板升级告警（`managed` 服务 JSON 输出零变更）。
- **多微服务工作区对存量项目的 4 项兼容性增强**：
  - **共享 Go 模块纳入 `go.work`**：`goairix.stack.yaml` 新增可选顶层 `modules` 列表（如 `./proto`、`./pkg`），`stack sync` 自动纳入工作区 `go.work` 实现跨仓库本地联调；
  - **远端版本化 `replace` 自动汇总与单服务 `goWork: false` 隔离**：`SyncWorkspaceGoWork` 自动取工作区最高 semver 汇总私有虚拟模块的远端 `replace`（不影响无远端 `replace` 的标准工作区），并支持在 `services.<alias>` 上配置 `goWork: false` 将依赖不兼容旧库的个别存量服务以 `GOWORK=off` 隔离编跑；
  - **托管网关路由保留与自动注册解耦**：`gateway` 新增可选 `preserveRoutes: true`（同时自动识别 `gateway.yaml` 路由显式引用的服务名），在不覆盖既有 `gateway.yaml` 鉴权方案与复杂路由的前提下照常启用服务网关注册（`registry`）或注入静态上游（`static`）；
  - **兼容旧版 MinIO / S3 凭证键名**：`applyInfraBindings` 自动检测目标配置是否使用旧键名 `access_key_id` / `access_key_secret` 并按原键写入，不污染新版 `access_key` / `access_secret` 配置。

## [v1.3.4] - 2026-12-22

### Added
- **全面升级内嵌 AI Agent 技能 `goairix-cli` 为三层渐进式披露结构（`SKILL.md` + `references/`）**：
  - 精炼主指南 [skills/goairix-cli/SKILL.md](skills/goairix-cli/SKILL.md)（201 行），强化中英双语触发描述、单服务/多微服务心智模型、非交互阻塞安全红线、9 条高频踩坑速避、任务路由表与 8 套端到端剧本（Playbooks A–H）；
  - 新增 4 份按需加载参考手册：`references/commands.md`（全量命令/参数/环境变量）、`references/stack-schema.md`（`goairix.stack.yaml` `schemaVersion: 2` 全字段与 `etcd` 增量合并语义）、`references/components-ddd.md`（13 组件与 3 别名依赖图、`module add`/`proto` 规范与 DDD AST 红线）、`references/json-contracts.md`（16 个 JSON 契约、退出码与故障排查决策表）；
  - `skills.CLISkillFiles()`、`scaffold.InstallSkillWithOptions`、`goairix new --dry-run` 与 `goairix skill install [--update]` 全面支持多文件技能目录原子安装与覆盖升级（保持 CRLF 容忍、并发安装安全与符号链接防护）；
  - `goairix check` / `goairix stack check` 的 `skill_status` 升级为校验整套 `SKILL.md` 与 `references/*.md` 新鲜度，并新增自动化单测守卫确保全部 CLI 命令与模板组件在技能中零遗漏。
- **在服务与工作区 `AGENTS.md` 中引导 AI Agent 优先使用 CLI 技能（对齐 `app@af4e3a6`）**：
  - 服务模板 [AGENTS.md.tmpl](internal/scaffold/templates/base/AGENTS.md.tmpl)（与上游 `goairix/app` 零漂移对齐）和工作区指南生成模板（`goairix stack init` / `stack sync`）均显式引导 AI Agent 优先阅读并遵循 `.agents/skills/goairix-cli/SKILL.md` 及 `references/` 参考手册开展脚手架、联调、巡检与构建工作。

## [v1.3.3] - 2026-12-21

### Fixed
- **修复 `Dockerfile` 模板同时传入 HTTPS 凭据与 SSH 时的鉴权冲突（对齐 `app@c6df8c9` 与 `gateway v0.4.3`）**：当已通过 `--secret`（`netrc` / `git_credentials`）或 `GIT_PRIVATE_CRED` 配置 HTTPS 鉴权时，不再追加 `git config url.git@<host>:.insteadOf` 覆盖 HTTPS；仅在未启用 HTTPS 鉴权且通过 `ssh-add -l` 确认 SSH Agent 实际加载了密钥时启用 SSH 改写。
- **修复初始提交触发后台 Git GC/Maintenance 引起的临时目录竞态**：`scaffold.createInitialCommit` 与 `stackweb` 测试显式传入 `gc.auto=0` 与 `maintenance.auto=false`，避免 macOS 下 `git commit` 派生后台进程干扰临时目录清理。

## [v1.3.2] - 2026-12-21

### Added
- **容器镜像构建支持 BuildKit `--secret` 与 `--ssh` 私有依赖鉴权**：
  - `goairix.stack.yaml` 的顶层 `image`、`services.<alias>.image` 与 `gateway.image` 新增 `secrets` 与 `ssh` 列表字段，`goairix build` / `goairix stack build` 新增可重复传入的 `--secret <spec>` 与 `--ssh <spec>` 参数（含 `--ssh default` Tab 补全，按 `id` 逐层覆盖：工作区 → 服务/网关 → 命令行）；
  - 自动展开 `~` 用户目录路径与工作区相对路径，配置 `secrets`/`ssh` 时自动切换 `docker buildx build --load` 并默认启用 `DOCKER_BUILDKIT=1`，同步扩展 `build --json` / `stack build --json` 契约字段；
- **升级服务与网关 `Dockerfile` 模板（对齐 `app@c2e4f59` 与 `gateway v0.4.2`）**：
  - `Dockerfile.tmpl` 与 `goairix/gateway v0.4.2` 根目录 `Dockerfile` 内置 BuildKit `--mount=type=cache,target=/go/pkg/mod` 依赖缓存，并同时支持 `--secret`（`netrc` / `git_credentials`）、`--ssh`（配合 `GIT_PRIVATE_HOST` 自动 `ssh-keyscan` 与 `insteadOf`）及 `--build-arg` 三种私有 Go 模块拉取鉴权，构建结束自动清理临时凭据实现镜像层零密钥残留。

## [v1.3.1] - 2026-12-21

### Added
- **容器镜像标签生成规则引擎（`image.tag` 与 `--tag`）**：
  - 支持内置预设规则：`datetime` / `timestamp`（年月日时分秒 `YYYYMMDDHHmmss`）、`date`（`YYYYMMDD`）、`unix`、`git-sha`、`git-tag`、`git-branch`、`branch-sha`、`datetime-sha`、`timestamp-sha`；
  - 支持 `{占位符}` 组合模板（如 `dev-{datetime}`、`"{branch}-{date}-{sha}{git-dirty}"`、`ci-{env:BUILD_NUMBER:-local}-{sha}`），覆盖 `{datetime}`、`{timestamp}`、`{date}`、`{time}`、`{unix}`、`{git-sha}`/`{sha}`、`{git-tag}`、`{git-branch}`/`{branch}`、`{git-dirty}`、`{service}`、`{workspace}`、`{env:VAR[:-default]}`；
  - 同一批 `goairix stack build` 中所有服务共享统一构建时间戳，分支名/环境变量/标签自动清洗为合法 OCI 标签字符，`git-tag` 优先匹配服务自身发布标签并跳过 `api/v*` 契约子模块标签，并在清单加载阶段严格校验未知占位符与非法标签；
  - 同步补充 `--tag` 预设 Shell Tab 补全、配置示例、使用手册与 AI Skill 剧本。

## [v1.3.0] - 2026-12-20

聚焦**单体与多微服务工作区容器镜像构建（含多架构 Buildx 与私有仓库基础镜像配置）**、**生产级多阶段 Dockerfile 模板**与 **`stack web` 实时基础设施拓扑连线**的功能版本。

### Added
- **单体与工作区容器镜像构建（`goairix build` & `goairix stack build`）**：
  - 新增单体命令 `goairix build` 与工作区命令 `goairix stack build [alias...]`（支持构建全部服务、指定单个或多个服务及 `gateway`），完整接入中英文帮助、Shell Tab 补全、`--dry-run` 预检与 `--json` 结构化输出（纳入 16 个稳定 JSON 契约回归锁，见 [docs/compatibility.md](docs/compatibility.md)）。
  - 支持灵活的镜像架构选择：默认按构建机当前架构（`linux/<GOARCH>`）构建并加载到本地 Docker（`--load`）；支持 `--platform` 指定单架构或逗号分隔多架构（含 `amd64` / `arm64` / `all` 简写），多架构自动切换 Docker Buildx 并要求配合 `--push` 推送或 `--output <dir>` 导出 OCI tar 归档，未指定时提前给出清晰错误。
  - `goairix.stack.yaml` 新增顶层 `image` 区块及每服务/网关覆盖（`services.<alias>.image` / `gateway.image`），支持配置 `registry`、镜像命名 `format` 模板（占位符 `{registry}` / `{workspace}` / `{service}` / `{app}` / `{tag}`）、`tag`（字面量 / `latest` / `git-sha` / `git-tag`）、`platforms`、`push`、`dockerfile` 与 `buildArgs`。
  - **私有仓库基础镜像与 Alpine 源可配置**：`image` 配置块与命令行均支持 `builderImage`（`--builder-image`）、`runtimeImage`（`--runtime-image`）与 `alpineMirror`（`--alpine-mirror`），按「工作区 → 服务/网关覆盖 → 命令行参数 → `--build-arg`」逐层覆盖并自动注入 `BUILDER_IMAGE`、`RUNTIME_IMAGE`、`ALPINE_MIRROR`（同时自动透传工作区 `goProxy` / 宿主机 `GOPROXY`）。
  - **兼容旧版网关检出**：未发现 `gateway/Dockerfile` 时自动回退到 `deploy/docker/gateway.Dockerfile` 并同时注入 `GO_IMAGE` 与 `BUILDER_IMAGE`；默认托管网关钉选升级至 `goairix/gateway v0.4.1`（内置根目录生产 `Dockerfile`）。
- **服务模板内置多阶段生产 `Dockerfile`（对齐 `app@7be34ef`）**：
  - 新建服务与 `goairix upgrade` 升级后的项目默认包含多阶段生产 `Dockerfile`（非 root `app` 用户、TCP 健康检查 `SERVER_HEALTH_PORT`、支持 `BUILDER_IMAGE` / `RUNTIME_IMAGE` / `ALPINE_MIRROR` / `GOPROXY` 构建参数）与精简 `.dockerignore`，并同步上游 `cmd/app/app.go` 的 `sync.WaitGroup.Go` 优雅关闭重构。
- **`stack web` 架构拓扑补全服务到中间件真实连线**：
  - 后端基于各服务 `.goairix.yaml` 组件清单与实际配置推导 `infra_edges`（覆盖 `etcd`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`），前端 SVG 拓扑图按真实依赖绘制服务到中间件连线，支持节点悬浮高亮关联路径与带背景胶囊的路由前缀标签。
- **文档、AI Skill 与配置示例全面对齐**：
  - 更新 [docs/goairix.stack.example.yaml](docs/goairix.stack.example.yaml)、[docs/user-guide.md](docs/user-guide.md)、[skills/goairix-cli/SKILL.md](skills/goairix-cli/SKILL.md)（新增「剧本 F：构建容器镜像与私有仓库基础镜像」）、工作区 `AGENTS.md` 生成模板与服务 `README.md.tmpl`。

### Fixed
- **修复 Windows CI 热重载恢复测试偶发超时**：`TestRunSingleDevHotReloadAndBuildFailureRecovery` 改用并发安全 `syncBuffer` 明确等待 `"Build failed"` 日志后再写入修复版本，并将热重载等待超时提高至 30 秒，消除高负载 Runner 下的时序竞争。

## [v1.2.0] - 2026-12-20

聚焦**交互式命令行体验升级**、**内置单二进制本地 Web 管理台（`stack web`）**与 **GoLand IDE 调试体验修复**的功能版本。

### Added
- **内置本地 Web 管理控制台（`goairix stack web`）**：
  - 零外部构建依赖、纯 Go 单二进制内嵌（`//go:embed`），默认监听 `127.0.0.1:18800` 并自动打开浏览器（支持 `--listen` / `--no-browser` 及多工作区端口自动顺延 `18800~18819`），`Ctrl+C` 优雅退出不影响已运行服务；
  - 提供 6 个功能视图：**总览**（KPI、服务/网关状态、端口、路由、Git 分支与一键启停/重编译重启）、**实时日志**（SSE 增量日志流、按目标/级别/关键字过滤、暂停滚动、复制与下载，覆盖原生服务、网关与本地 Docker 中间件）、**路由与拓扑**（SVG 架构调用拓扑图、HTTP 路由表、gRPC 调用关系与直连端点）、**中间件**（本地/外部状态、Endpoint 复制、凭据隐藏/显露与 Web UI 快捷入口）、**环境变量**（敏感值遮罩与一键复制 `export`）及 **巡检与 Go 工具链**（按需运行 `stack check` 与 `stack go status/list`）；
  - 写接口内置本地 Origin + `X-Goairix-Request` 防护及按目标操作防重锁，前端支持深色/浅色主题、中英文实时切换与窄屏响应式顶部导航栏；
  - 同步接入 Shell 补全、帮助文本、`SKILL.md` 与工作区 `AGENTS.md`（已将 `stack web` 纳入 AI Agent 禁止前台阻塞清单）。
- **交互式内联 TUI 单选/多选选择器**：
  - `goairix new`、`goairix stack service new` 与无参 `goairix add` 在真实终端中自动展示带中英文说明的组件复选列表（`↑/↓` 移动、空格勾选、`a` 全选/重置、回车确认、依赖实时校验；非 TTY 自动回退编号/名称输入）；
  - `goairix stack init` 中间件选择、`stack init` / `stack gateway add` 网关发现模式（`registry`/`static`）与配置模式（`etcd`/`local`）、以及 Go SDK 选择均升级为内联 TUI 选择器；
  - 新增 5 个无参交互式单选快捷入口：`stack ide`、`stack restart`、`stack shell`、`stack service remove`、`stack go use`（非 TTY 仍严格返回用法错误，不破坏 CI/脚本）。

### Fixed
- **修复 GoLand IDE 断点调试读不到配置文件**：`.run/goairix-*.run.xml` 的 `<parameters>` 不再依赖 GoLand 无法在程序参数中展开的 `$PROJECT_DIR$` 宏，改为写入正斜杠规范化的具体配置路径（兼容 Windows），同时将 `<module name="...">` 对齐工作区目录名。
- **修复只读 Git 状态探测偶发改写 `.git/index` 与锁竞争**：`stack status` / `stack web` / `stack proto status` 中的只读 `git status --porcelain` 统一加上 `--no-optional-locks`，避免在高频轮询或 macOS CI 中触碰 `.git/index.lock` 与索引缓存；同步隔离 `TestStackServiceAdd` 的 Git 环境配置。

## [v1.1.4] - 2026-12-18

### Changed
- **本地 etcd 配置中心改为「首次初始化 + 增量基准补齐」模式**：`goairix stack up` / `stack restart` 不再暴力覆盖 etcd 中已有配置：
  - 仅在 etcd 尚无对应 Key（或仅含空内容/注释）时用本地合成基准初始化；
  - 后续仅基于 `yaml.Node` 递归（大小写不敏感）补齐本地新增且 etcd 中尚不存在的配置项，完整保留你在 etcd / `etcd-manager` 中修改的既有配置、显式 `null` 与注释；无新增项时不执行 `Put`、不触发多余 watch 推送；
  - 托管网关的 `routes` 列表支持按路由 `name` 增量追加新服务路由，同时绝对不覆盖已有路由的鉴权/限流/自定义规则；
  - 所有 etcd 写入改用 `Txn` CAS 事务（`CreateRevision == 0` / `ModRevision == prev`），避免覆盖并发编辑。

## [v1.1.3] - 2026-12-18

> 包含 `v1.1.1`（`gateway.routePrefix` 与 `stack gateway add|remove`）与 `v1.1.2`（GoLand `.idea/vcs.xml` 多仓库自动映射与 IDE 配置自动刷新）的全部变更，并修复了 Release 流水线测试。

### Fixed
- 修复 `tests/integration/testdata/terminal.py` 未适配 `stack init` 新增的「网关全局路由前缀（默认 `/v1`）」交互询问导致 CI 与 Release 流水线 `TestInteractiveTerminal` 超时失败的问题，并同步更新 `completion.py` 补全断言。

## [v1.1.2] - 2026-12-18

### Added
- `goairix stack ide goland`（及 `all`）自动将工作区根目录、`gateway/` 与所有已检出业务服务 Git 仓库注册到 `.idea/vcs.xml`，避免 GoLand 将根目录 `.gitignore` 中的子服务仓库显示为褐色 ignored 目录并自动展示各仓库分支标签。
- 新增 `RefreshExistingIDEConfigs` 自动刷新机制：当工作区已存在 `.idea/`、`.run/` 或 `.vscode/` 时，执行 `stack service new|add|remove`、`stack gateway add|remove`、`stack sync` 或 `stack up` 后会自动同步刷新 `.idea/vcs.xml`、`.run/goairix-*.run.xml`、`.idea/workspace.xml` 及 `.vscode/` 调试与工具链配置。

## [v1.1.1] - 2026-12-18

### Added
- `goairix.stack.yaml` 的 `gateway` 配置块新增 `routePrefix` 字段（如 `/v1`），合成网关运行时配置（`local` 与 `etcd` 模式）时自动写入 `server.route_prefix`，并联动展示在 `stack routes`、`stack routes --json`（新增可选 `gateway_route_prefix`）、`stack up` 启动摘要与工作区 `AGENTS.md`（含表格与拓扑树）。
- `goairix stack init` 启用网关时交互询问全局路由前缀（默认 `/v1`，输入 `-` 不设前缀）。
- 新增 `goairix stack gateway add|remove` 子命令与 Shell 补全，支持在已有工作区随时添加或移除本地托管网关（默认路由前缀 `/v1`，写入前自动规范化路径并校验目录冲突）。

## [v1.1.0] - 2026-12-18

聚焦**多微服务工作区 Go 工具链团队协同治理**、**IDE 零配置体验**与**本地中间件可用性修复**的功能增强版本。

### Added
- **工作区 Go 版本管理与团队对齐**：
  - `goairix.stack.yaml` 新增 `goVersion` 字段，支持声明团队共享的目标 Go 版本（默认跟随最低版本 `1.26.11`），并支持按需从官方源动态校验下载任意官方 Go 版本（`>= 1.26.11`）。
  - `goairix stack init` 新增 `--go-version`、`--go <stack|system|path>` 参数与交互式 Go SDK 选择，配置保存到机器本地 `.goairix/go.json` 后，后续 `stack service new` 自动沿用，无需重复选择。
  - 新增 `goairix stack go [status|list|use|install|env|clean]` 子命令族与 Shell 补全，统一查看、切换、下载、导出环境变量与清理工作区私有 Go SDK，并将 `stack go status --json`、`stack go list --json`、`stack go env --format json` 纳入 14 个稳定 JSON 契约回归锁（见 [docs/compatibility.md](docs/compatibility.md)）。
  - `goairix stack sync [--no-go]` 自动对齐团队 `git clone` 或 `git pull` 升级 `goVersion` 后的本机 Go SDK 及各服务 `.goairix.local.mk`；`doctor`、`stack context` 与工作区 `AGENTS.md` 同步感知工作区 `goVersion` 漂移。
- **工作区 `go.work` 与 IDE 体验增强**：
  - `SyncWorkspaceGoWork` 纳入托管 `gateway` 模块并自动对齐工作区 `goVersion`，`stack up` 不再静默吞掉 `go.work` 同步错误。
  - `goairix stack ide` 自动将工作区 `GOROOT`、`GOTOOLCHAIN` 与 `GOPROXY` 无损合并写入 `.vscode/settings.json`、`.vscode/launch.json`、`.run/goairix-*.run.xml` 以及工作区根目录、`gateway/` 与各服务子目录的 `.idea/workspace.xml`，彻底避免被全局 `go env` 中的旧版 `GOTOOLCHAIN` 劫持。
- **完整配置示例与 CI 护栏**：
  - 新增全字段中文注释参考文件 [docs/goairix.stack.example.yaml](docs/goairix.stack.example.yaml)（附单测校验其合法性）。
  - CI 新增 `integration-smoke` 集成烟测作业，Release 工作流新增 `workflow_dispatch` `skip_tests` 应急选项。

### Fixed
- 修复官方下架 `minio/minio:latest` 镜像导致本地 MinIO 底座无法拉取的问题，将默认镜像切换为多架构兼容的 `satantime/minio-server:RELEASE.2024-03-21T23-13-43Z`。
- 修复 `stack go use <version>` 失败时提前改脏清单、`stack go env` 导出过期 SDK、`stack init --go` 交互调高 `goVersion` 绕过校验、嵌套服务目录（如 `services/order`）路径解析及 macOS 软链相对路径错位等问题。
- 工作区 `.gitignore` 默认排除整个 `.idea/` 与 `.vscode/` 目录，热重载文件监听一并忽略 `.vscode`。
- 修复 `tests/integration/module_test.go` 中 `wirecheck.GRPC` 缺少 `*config.Config` 注入参数的编译问题。

## [v1.0.0] - 2026-12-14

**Goairix CLI 首个正式稳定版（GA）！**

`v1.0.0` 正式兑现 [docs/compatibility.md](docs/compatibility.md) 中的 `1.x` 稳定性承诺，完整覆盖单体 DDD 服务脚手架、本地多服务 `stack` 开发工作区、AI Agent 协同上下文与跨平台工具链治理。

### Highlights
- **双路线完整开发闭环**：支持单体服务（`goairix new` / `module add` / `add` / `upgrade` / `dev`）与多服务本地工作区（`goairix stack init` / `service new|add` / `up [--watch]` / `dash` / `routes` / `shell` / `link` / `proto release|sync`）。
- **灵活的数据库策略**：支持每服务按名独立建库（默认）、工作区级共享库（`infra.<driver>.database`）与单服务 `--database` 覆盖，并内置多服务共享库并发迁移告警。
- **零配置微服务联调与契约闭环**：基于工作区 `go.work` 解析未发布 `api/` 契约、基于本地 etcd 零配置 `clients.Dial("<peer>.<Service>")` 服务发现，配合 `goairix/rpc v0.3.6` 完整透传标准 gRPC 状态码，并由 `proto release` + `stack proto sync` 收口正式发布。
- **AI Agent 友好与稳定 JSON 契约**：内置 `context` / `stack context` 只读上下文快照、自动同步工作区 `AGENTS.md` / `CLAUDE.md` / `GEMINI.md` 与 `SKILL.md` 任务剧本，11 个 `--json` 契约均有回归测试锁定。
- **跨平台（macOS / Linux / Windows）与供应链安全**：提供官方预编译多平台二进制、SHA-256 校验和与 GitHub SLSA Build Provenance Attestation；`doctor` 自动诊断 Go 工具链及 `golangci-lint`/`shadow` 编译版本兼容性。

> 相比 `v1.0.0-rc.2`，`v1.0.0` 补充了纯净 CI 环境下的契约测试 Git 身份隔离，并将 CLI 与模板包版本正式提升为 `v1.0.0`。

## [v1.0.0-rc.2] - 2026-12-14

基于单体与微服务全链路真实业务开发实测反馈打磨后的第二个 GA 候选版本。

### Added
- 支持工作区级共享数据库配置（`infra.postgres.database` / `infra.mysql.database`），建立 4 层数据库名解析优先级（`services.<alias>.database` > `infra.<driver>.database` > `configs/config.yaml` > `alias`），默认仍保持每服务独立库。
- `goairix new`、`goairix stack init`、`goairix stack service new/add` 新增 `--database <name>` 标志及对应交互式向导与 Shell 补全；`stack up`、`stack check` 与 `stack context` 新增多服务共享数据库并发迁移告警。
- `goairix module add` 在 `grpc-server` 服务上自动生成 `metadata.UnimplementedServiceRegister` 与 `RegisterMetadata()` 骨架，并在完成后按启用组件输出下一步挂载清单。
- `goairix doctor` 新增 `shadow` 预提交分析器检查，并通过 `debug/buildinfo` 校验 `golangci-lint` 与 `shadow` 的编译 Go 版本，低于 `go1.26` 时直接以 `[WARN]` 给出重装命令。

### Changed
- 模板内置 `github.com/goairix/rpc` 依赖升级至 `v0.3.6`（修复 `ErrorHandlingInterceptor` 覆盖标准 gRPC status code 的问题），同步 `goairix/app` (`ec7898a`)。
- 清理渲染后 `configs/config.yaml` 的多余连续空行，并为启用 `database` 的单体项目默认填充 `database: <project_name>`，避免误连本地默认 `postgres` 系统库。

### Fixed
- 修复 `goairix proto release` 传 `--dry-run` / `--skip-breaking` 时参数解析落入位置参数报错的问题。
- 修复 `goairix check --staged --json` 未读取内置模板版本导致 `latest_template` 为空的问题。
- 修复 `goairix stack env <alias> --format shell` 输出未对含空格路径加引号的问题。
- 修复 `goairix module add` 生成的 `internal/di/modules/<name>.go` 中 `github.com/google/wire` 与本模块 import 缺少空行分组的问题。

## [v1.0.0-rc.1] - 2026-12-13

`v1.0.0` GA 候选预发布版本，用于实弹验证完整的 GA 契约、依赖升级、社区治理配置与 Release 构建溯源流水线（详见 [docs/compatibility.md](docs/compatibility.md)）。

### Added
- 补齐开源社区治理配置：[CONTRIBUTING.md](CONTRIBUTING.md)、[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)、GitHub YAML Issue Forms 模板、PR 验证清单模板与分组按月巡检的 `.github/dependabot.yml`。

### Changed
- 升级 CLI 自身 Go 依赖包（`go.etcd.io/etcd/client/v3` `v3.7.4`、`golang.org/x/mod` `v0.44.0`、`golang.org/x/sys` `v0.51.0`、`golang.org/x/term` `v0.49.0`、`go.uber.org/zap` `v1.28.0`）。
- 同步更新 [docs/user-guide.md](docs/user-guide.md) 补齐 `context` / `stack context` 命令、本地中间件 Docker 说明与 GitHub Release 二进制及 Attestation 校验步骤。

## [v0.14.2] - 2026-12-13

### Added
- 新增 `goairix context [--json]` 与 `goairix stack context [--json]` 聚合只读上下文快照命令，面向 AI Agent 一次获取工作区/服务的运行状态、路由、gRPC 拓扑、组件清单、Proto 契约状态、Agent 文档状态与架构告警，并纳入 11 个稳定 JSON 契约回归测试。
- 增强工作区自动生成的 `AGENTS.md`（加入 AI Agent 开发与联调守则、非交互防阻塞红线、只读生成物边界与验证闭环）及 `stack dash` 非 TTY 降级提示。
- 升级内嵌技能 [skills/goairix-cli/SKILL.md](skills/goairix-cli/SKILL.md) 为任务剧本（5 套端到端 Playbooks + 非交互安全守则），并为本 CLI 仓库补充自身开发指南 `AGENTS.md` / `CLAUDE.md` / `GEMINI.md`。

### Changed
- 按 GA 水准重写 [README.md](README.md)（双路线快速开始、AI Agent 协作专章、场景分组命令速查与官方安装校验指引）。
- 按 `schemaVersion: 2` 实际架构重绘 `docs/assets/microservices.svg` 并同步更新 `docs/assets/monolith.svg`。

## [v0.14.1] - 2026-12-13

### Added
- 统一全部手写命令行参数的 `--flag=true|false` 布尔值解析行为，与标准 `flag.FlagSet` 保持一致。
- 新增覆盖全部 9 个 `--json` 输出命令的字段契约回归测试，锁定 GA JSON Schema。
- Release 工作流新增 GitHub Artifact Attestation（`actions/attest-build-provenance@v2`），为预编译二进制与模板包签发 SLSA 构建溯源证明。
- 新增 [docs/compatibility.md](docs/compatibility.md)、[SECURITY.md](SECURITY.md) 与本变更日志。

### Fixed
- 修复工作区 `go.work` 关联未发布对端 `api/` 契约后，执行 `goairix add` / `upgrade` 在隔离候选目录中运行 `go mod tidy` 报错 404 的问题（校验阶段临时注入并在提交前自动清除，保持服务 `go.mod` 零 `replace`）。
- 修复非 root MinIO 镜像（如 `alpine/minio`）挂载 Docker 命名卷 `/data` 权限拒绝的问题（为本地 MinIO 容器显式设置 `user: "0:0"`）。
- 将工作区 Go SDK `.tar.gz` 解压改为纯 Go 标准库实现（`compress/gzip` + `archive/tar` + `os.OpenRoot`），解决 Windows Git Bash 下 GNU `tar` 将盘符路径误判为远程主机的问题。

## [v0.14.0] - 2026-12-13

### Added
- 支持 `GOAIRIX_TEMPLATE_BASE_URL` 自定义模板包镜像地址，支持内网/离线环境执行历史版本 `goairix add` 与 `goairix upgrade`；支持继承系统代理与仓库级下载校验。
- `goairix doctor` 新增 Docker Engine 状态探测与诊断提示；`goairix version` 输出编译 Go 版本及 VCS 修订元信息。
- CI 新增 Windows 全量单测矩阵与 `tests/stack` 集成测试作业。

### Fixed
- 修复 Windows 11 实机进程终止（`taskkill /PID /T /F`）与重编译替换 `.exe` 的句柄锁冲突问题。
- 修复 `pids.json` 并发读写锁及 Windows NTFS 重命名重试、`ide.go` 对 `.cmd`/`.bat` 启动器的处理。
- 修复 `stack link` 中文输出参数错位、`RunServiceGen`/`TryRunWire` 硬编码 `GOWORK=off` 导致 `wire` 无法解析工作区联调依赖、以及 `findDevTool`/`findBufBinary` 忽略 `GOAIRIX_TOOL_CACHE` 的问题。
- 收紧 `resolve_pack` 下载地址校验，拒绝查询串/片段并限制 GitHub 重定向目标主机。

## [v0.13.0] - 2026-12-13

### Added
- `stack link` 改为基于工作区根目录 `go.work`（自动加入 `.gitignore`）解析跨服务 `api/` 契约，不再向服务 `go.mod` 写入相对路径 `replace`。
- 新增 Proto 契约版本闭环命令：`goairix proto status`、`goairix proto release <vX.Y.Z>`（自动执行 `buf lint`、`buf breaking` 检查并打 `api/vX.Y.Z` 标签）、`goairix stack proto status|sync`。
- `goairix check [--staged]` 新增 `go.mod` 跨仓库本地 `replace` 红线检查。

## [v0.12.0] - 2026-12-13

### Added
- 零配置 etcd gRPC 服务发现：开启 `infra.etcd` 后直接通过 `clients.Dial("<peer>.<Service>")` 自动发现并缓存连接，同步 `goairix/app` (`0078621`) 与 `goairix/rpc` (`v0.3.5`)。
- `stack dash` 升级为全屏分栏交互式 TUI 控制台（实时日志折行/水平滚动/`v` 分页器、路由视图、配置视图、中间件视图、快捷启停与过滤）。
- `stack init` 自动生成并持续同步工作区级 `AGENTS.md` / `GEMINI.md` / `CLAUDE.md` 服务拓扑上下文；`goairix new` 自动完成干净的初始 Git 提交。
- 新增 `goairix module add --with-repo`、`goairix proto new`、`goairix check --staged`、`goairix stack upgrade`、`goairix stack deps sync`、`goairix stack ide <vscode|goland|all> [--open]`、`goairix stack open`、`goairix stack shell`、`goairix stack routes` 与交互式 `stack up --watch` 控制台。

## [v0.11.1] - 2026-12-13

### Added
- 正式切换 `goairix stack` 至 `schemaVersion: 2` 本机原生开发工作区架构（托管网关与业务服务本机编译运行，按需启用单节点本地/外部开发中间件：`etcd`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`）。
- 新增 `goairix dev`、`goairix gen`、`goairix check`、`goairix doctor`、`goairix upgrade` 三方安全模板升级器与 `cmd/appsync` 模板漂移校验工具。
- 支持工作区私有 Go SDK 自动测速下载、`goProxy` 统一配置与本地代理探测。

## [v0.10.0] - 2026-12-12

### Added
- 新增 `--components full` 组件别名，与 `goairix/app` 全量组件保持同步。
- 同步 `goairix/app` `fs/v2` 存储与基础设施更新。

## [v0.9.0] - 2026-12-10

### Added
- 新增 `stack logs`、`stack config get/diff`、`--json` 结构化输出、`GOAIRIX_LANG` 环境变量、PowerShell 补全与本地 Go SDK 复用。

## [v0.8.0] - 2026-12-09

### Added
- 首次引入 Windows x64 预编译二进制发布与平台适配。

## [v0.3.0] - [v0.7.2] - 2026-12-06 ~ 2026-12-08

### Added
- 初始服务脚手架（`new` / `add` / `module add`）、`stack` 多微服务工作区雏形（`schemaVersion: 1`）、内嵌模板包锁与兼容性升级机制。
