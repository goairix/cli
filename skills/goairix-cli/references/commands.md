# Goairix CLI 完整命令、参数与环境变量手册

本参考文件与 `internal/cli/commands.go` 单一真相源保持完全一致。查阅某命令具体参数、工作目录要求或环境变量时使用本文件。

## 目录
- [全局规则与环境变量](#全局规则与环境变量)
- [通用命令（任意目录）](#通用命令任意目录)
- [单服务命令（服务父目录或根目录）](#单服务命令服务父目录或根目录)
- [多微服务工作区命令（`goairix stack ...`）](#多微服务工作区命令goairix-stack-)

---

## 全局规则与环境变量

### 全局参数规则
- **语言切换**：`--lang=en|zh`（全局标志，可置于子命令前）或环境变量 `GOAIRIX_LANG=en|zh`（默认 `en`）。切换语言只影响人类可读提示和错误，**绝不改变 `--json` 输出字段名**。
- **布尔参数统一语法**：所有布尔标志均支持 `--flag`、`--flag=true`、`--flag=false`（非法值返回明确错误并退出 `1`）。
- **帮助查看**：任意命令及子命令支持 `-h` / `--help`（如 `goairix stack build --help`）。
- **组件参数分隔符注意**：
  - `new --components` / `stack service new --components`：**逗号分隔**（如 `--components http,grpc-server,redis`）。
  - `add <component...>`：**空格分隔**（如 `goairix add health redis`）。

### 环境变量清单
| 环境变量 | 作用与约束 |
| --- | --- |
| `GOAIRIX_LANG` | 默认输出语言：`en`（默认）或 `zh` |
| `GOAIRIX_TEMPLATE_BASE_URL` | 内网/镜像历史模板包基址。仅允许 `https://` 或本机 `http://127.0.0.1` / `http://localhost` / `http://[::1]`（不允许 `file://`、查询串或凭据），按 `<base>/<version>/goairix-templates.zip` 下载并严格校验 `.goairix.yaml` 的 `sha256` |
| `GOAIRIX_TOOL_CACHE` | 覆写 CLI 缓存开发工具的根目录（默认走 `XDG_CACHE_HOME` 或系统用户缓存目录） |
| `GOPROXY` | 创建服务、运行测试与构建容器镜像时的 Go 模块代理（工作区 `goairix.stack.yaml` 中的 `goProxy` 优先；构建镜像时若未显式传 `--build-arg GOPROXY=...` 会自动透传） |
| `GOWORK` | 设为 `off` 可屏蔽祖先目录的 `go.work`（单独维护独立服务或 `cli` 仓库时常用；工作区跨服务本地联调未发布 `api/` 时须保持开启） |
| `GOTOOLCHAIN` | 控制 Go 自动工具链切换；CLI 最低要求 `go1.26.11` |
| `DOCKER_BUILDKIT` | `goairix build` / `stack build` 使用 Buildx 或 `--secret`/`--ssh` 时自动注入 `DOCKER_BUILDKIT=1` |
| `PAGER` | 仅人工终端在 `stack dash` 中按 `v` 查看原始日志时使用 |

---

## 通用命令（任意目录）

| 命令与完整语法 | 作用 |
| --- | --- |
| `goairix context [--json]` | 自动识别当前目录为 `workspace` / `service` / `empty`，输出聚合只读上下文快照（AI Agent 首选入口） |
| `goairix version [--json]` | 查看 CLI 版本、Go 构建版本、VCS 提交、内置模板版本、SHA-256 与上游 `app` 提交 |
| `goairix doctor [--json]` | 诊断 `go`（必选）、`git`（必选）、`wire`、`golangci-lint`（校验编译所用 Go 版本）、`shadow`（校验编译所用 Go 版本，过旧会阻塞 `pre-commit`）、`buf`、`docker`（含 `docker compose` 插件与 daemon 存活） |
| `goairix skill install [--dir <path>] [--update]` | 向已有目录安装 `.agents/skills/goairix-cli/`（含 `SKILL.md` 与 `references/`）；目标已有不同内容时拒绝覆盖，传 `--update` 原子覆盖升级 |
| `goairix completion <zsh\|bash\|powershell>` | 输出对应 Shell 的 Tab 补全脚本 |

---

## 单服务命令（服务父目录或根目录）

| 工作目录 | 命令与完整语法 | 说明与关键选项 |
| --- | --- | --- |
| 服务**父目录** | `goairix new <name> --go-module <path> [--components <list>] [--database <name>] [--dry-run]` | 创建独立服务。无 TTY 下 `--go-module` 必填；省略 `--components` 默认 `base`（`http,health`）；`full` 选全部 13 个组件；`--database` 需同时启用 `database` 组件。自动 `git init -b main`、装 hooks，有 Git 身份时自动首次提交 |
| 服务根目录 | `goairix adopt [--name <name>] [--components <list>] [--skill] [--force] [--dry-run] [--json]` | 纳管已有 Goairix 风格存量服务：自动探测 `go.mod` 与 `configs/config.yaml` 组件与能力并生成 `.goairix.yaml`（`mode: adopted`，无模板锁，绝不覆盖 `managed` 项目）；`--skill` 同步安装本技能，`--force` 刷新已有 `adopted` 记录 |
| 服务根目录 | `goairix add <component...> [--dry-run]` | 增量追加组件（**空格分隔**）。三方安全合并，自动处理上层工作区 `go.work` 临时隔离 |
| 服务根目录 | `goairix upgrade [--dry-run] [--yes\|-y]` | 基于 `.goairix.yaml` 模板锁先做只读预检，确认后三方合并升级框架层到最新内置模板（交互终端默认二次确认，非交互须传 `--yes`/`-y`，遇冲突不写任何文件） |
| 服务根目录 | `goairix module add <name> [--dry-run] [--no-wire] [--with-repo]` | 生成 DDD 业务模块并 AST 注入 `internal/di/module.go`；自动跑 `wire`（`--no-wire` 跳过）；无 `database` 组件时加 `--with-repo` 生成内存仓储桩 |
| 服务根目录 | `goairix proto new <name> [--dry-run] [--no-gen]` | 需启用 `grpc-server`。在 `api/proto/<name>/v1/` 生成带项目唯一前缀的 `.proto` 并默认跑 `goairix gen`（`--no-gen` 跳过） |
| 服务根目录 | `goairix proto status [--json]` | 查看 `api/go.mod` 模块名、最新 `api/v*` 标签、未发布提交数与 `api/` 脏状态 |
| 服务根目录 | `goairix proto release [patch\|minor\|major\|vX.Y.Z] [--dry-run] [--skip-breaking]` | 校验 `api/` 干净、执行 `buf lint` 与 `buf breaking` 并打附注标签 `api/vX.Y.Z`。省略版本时：无历史标签默认 `v0.1.0`，否则默认 `patch`；`major` 自动放行 breaking |
| 服务根目录 | `goairix gen` | 统一执行当前服务的 Buf Proto（若启用 `grpc-server`）与 Wire 代码生成 |
| 服务根目录 | `goairix check [--staged] [--json]` | 检查 DDD 分层导入红线、禁止跨仓库 `go.mod replace`、提醒 `v0.0.0` 契约占位、模板/技能新鲜度、Git hooks 与 `.golangci.yml`。`--staged` 只检 Git 暂存区 blob（已接入 `pre-commit`） |
| 服务根目录 | `goairix dev [--config <path>] [--no-watch]` | 本机热重载运行单服务（**默认阻塞**；非交互 Agent 勿前台直跑） |
| 服务根目录 | `goairix build [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--image <ref>] [--file\|-f <path>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--build-arg K=V] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--no-cache] [--dry-run] [--json]` | 构建单服务容器镜像。`--platform`、`--build-arg`、`--secret`、`--ssh` 均可重复传入；多架构须配合 `--push` 或 `--output` |

---

## 多微服务工作区命令（`goairix stack ...`）

除 `stack init` 在工作区**父目录**执行外，其余 `stack` 命令均在含 `goairix.stack.yaml` 的工作区根目录执行。

### 工作区生命周期与服务/网关登记
| 命令与完整语法 | 说明 |
| --- | --- |
| `goairix stack init <name> [--go-version <ver>] [--go <stack\|system\|path>] [--go-module-prefix <prefix>] [--go-proxy <goproxy>] [--infra <list>] [--database <name>]` | 在父目录初始化 `schemaVersion: 2` 工作区。`--infra` 逗号分隔可选 `etcd,postgres,mysql,redis,rabbitmq,minio`；`--database` 设置全工作区共享库名（需同时启用 `postgres` 或 `mysql`） |
| `goairix stack gateway add [--path ./gateway] [--listen 127.0.0.1:8080] [--route-prefix /v1] [--discovery static\|registry] [--config-mode local\|etcd] [--repo <url> --branch <branch>]` | 启用本地托管 HTTP 网关。非交互默认 `--route-prefix /v1`；传 `'-'`、`''` 或 `'none'` 表示不设全局前缀 |
| `goairix stack gateway remove` | 从清单移除网关配置（**保留磁盘源码目录**） |
| `goairix stack service add <path> [--as <alias>] [--database <name>] [--repo <url> --branch <branch>] [--dry-run]` | 登记已有服务并同步 `go.work` 与 `AGENTS.md` 拓扑 |
| `goairix stack service new <name> [--go-module <module>] [--components <list>] [--database <name>] [--dir <path>] [--repo <url> --branch <branch>] [--dry-run]` | 创建独立仓库服务、完成首次提交、登记到清单并同步拓扑。若清单配了 `goModulePrefix`，可省略 `--go-module` |
| `goairix stack service remove <alias>` | 从清单移除服务登记（**保留本地源码目录**）并同步拓扑 |
| `goairix stack sync [--no-go]` | 克隆缺失的服务/网关 Git 仓库，刷新 `go.work`、`AGENTS.md` 拓扑、已有 IDE 调试配置，并对齐工作区 Go 工具链（`--no-go` 跳过工具链同步） |

### 运行、观测、调试与中间件操作
| 命令与完整语法 | Agent 安全性 | 说明 |
| --- | --- | --- |
| `goairix stack up [alias...] [--exclude <alias,...>] [--watch]` | 不带 `--watch` 安全；**带 `--watch` 阻塞** | 本机原生启动底座中间件、托管网关与全部/指定服务；`--exclude` 跳过正在 IDE 中断点调试的服务 |
| `goairix stack restart <alias\|gateway>` | 安全 | 秒级重新编译并重启单个服务或网关（编译失败保留旧进程） |
| `goairix stack down [--clean]` | 安全 | 停止工作区全部本机进程与本地容器底座；`--clean` 同时清理容器数据卷与 `.goairix/` 运行缓存 |
| `goairix stack status [--json]` | 安全 | 查看中间件、网关与服务的 PID、端口、健康状态、路由与 Git 分支/脏状态 |
| `goairix stack routes [--json]` | 安全 | 查看网关 HTTP 路由表、服务直连端口与 gRPC 调用拓扑 |
| `goairix stack context [--json]` | 安全 | 等价于工作区根目录运行 `goairix context --json`（强制要求在工作区内） |
| `goairix stack logs [target] [-f\|--follow] [--tail <n>] [--since <duration>] [--timestamps]` | **禁止 `-f`/`--follow`**；用 `--tail` 安全 | 查看单个服务、`gateway`、中间件或全部聚合日志 |
| `goairix stack env <alias\|gateway> [--format shell\|env\|json]` | 安全 | 输出本机独立运行或 IDE 调试所需的工作目录、合成配置路径、参数、端口与环境变量 |
| `goairix stack ide <vscode\|goland\|all> [--open]` | 不带 `--open` 安全 | 生成 `.vscode/launch.json` 与/或 `.run/*.run.xml`（均已加入 `.gitignore`） |
| `goairix stack open [gateway\|etcd\|rabbitmq\|minio] [--no-browser]` | **务必加 `--no-browser`** | 打印各 Web 控制台 URL 与默认凭据 |
| `goairix stack dash [alias...] [--tail <n>]` | **禁止 Agent 前台执行** | 仅人类交互终端：全屏分栏 TUI（`/` 搜索、`E` 仅错误、`r/u/x` 启停、`w` 折行、`v` 分页、`q` 退出） |
| `goairix stack web [--listen <addr>] [--no-browser]` | **禁止 Agent 前台执行** | 仅人类使用：内置本地 Web 管理控制台（默认 `127.0.0.1:18800`） |
| `goairix stack shell <postgres\|mysql\|redis> [service-alias]` | **禁止 Agent 前台执行** | 仅人类交互终端：直连本地/外部中间件 CLI（按服务名自动选库） |

### 跨服务协作、工具链、治理与构建
| 命令与完整语法 | 说明 |
| --- | --- |
| `goairix stack link [<caller> <peer>] [--unlink] [--static] [--no-manifest] [--no-tidy]` | 无参列出当前所有跨服务 `api` 契约关联；传 `<caller> <peer>` 通过工作区 `go.work` 建立关联；`--static` 额外写入静态 `grpcClients`；`--unlink` 解除；`--no-manifest` 不改清单；`--no-tidy` 跳过 tidy |
| `goairix stack proto status [--json]` | 查看工作区所有提供方与调用方的 `api/` 契约版本状态（`up-to-date` / `outdated` / `dev-placeholder` / `unreleased-peer` / `legacy-replace`） |
| `goairix stack proto sync [peer...] [--dry-run]` | 批量将工作区内调用方 `go.mod` 更新到最新 `api/v*` 标签并清理遗留跨仓库 `replace` |
| `goairix stack test [alias...]` | 批量运行工作区全部或指定服务的测试（自动用工作区 Go 工具链） |
| `goairix stack lint [alias...]` | 批量运行 Lint |
| `goairix stack gen [alias...]` | 批量运行 Buf Proto + Wire 代码生成 |
| `goairix stack check [--json]` | 全工作区巡检 DDD 红线、模板版本、技能状态、`goairix/*` 依赖漂移与共享数据库多服务迁移警告 |
| `goairix stack upgrade [--dry-run] [--yes\|-y] [alias\|gateway...]` | 先对全部选中服务与托管网关做只读预检，任一目标存在冲突即中止且零改动（并提示可单独升级的通过目标）；全部通过后需二次确认（非交互传 `--yes`/`-y`）再批量写入 |
| `goairix stack deps sync [--dry-run] [--no-tidy] [alias...]` | 统一对齐工作区内服务的 `github.com/goairix/*` 框架依赖版本 |
| `goairix stack go [status [--json] \| list [--json] \| use <ver\|stack\|system\|path> \| install [ver] \| env [--format shell\|env\|json] \| clean [--all]]` | 管理工作区 Go SDK（本机 SDK 或 `.go/` 私有 SDK）并同步各服务 `.goairix.local.mk`；`stack go --json` 等同 `stack go status --json` |
| `goairix stack build [alias...] [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--image <ref>] [--file\|-f <path>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--build-arg K=V] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--no-cache] [--dry-run] [--json]` | 构建全部或指定服务/网关（`gateway` 别名）容器镜像；同批次共享同一时间戳 |
