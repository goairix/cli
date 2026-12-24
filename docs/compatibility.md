# Goairix CLI 兼容性与版本契约

本文档定义 `goairix` CLI 在 `v1.x` 生命周期内的稳定性与向后兼容承诺，帮助团队安全地将 `goairix` 接入本地开发流程与 CI/CD 流水线。

## 1. 版本策略（SemVer 2.0.0）

- **主版本（`v1.x` -> `v2.0`）**：仅在移除已有稳定子命令/参数、破坏 `--json` 既有字段含义、或放弃旧版清单/锁文件格式时递增主版本。
- **次版本（`v1.y.0`）**：向后兼容地新增命令、组件、参数或 `--json` 可选字段；持续同步 `goairix/app` 模板改进。
- **修订版本（`v1.y.z`）**：缺陷修复、安全加固、文档更新与上游模板补丁同步。

### CLI 稳定版与上游 `goairix/*` 库版本解耦

`goairix` CLI 的 `v1.x` 契约承诺的是 **CLI 自身命令界面、退出码、JSON 输出结构、清单 Schema 与三方升级机制的稳定性**。模板所生成的业务服务依然按 `goairix/app` 的最新推荐版本引用 `github.com/goairix/*` 生态库（部分库仍处于 `v0.x` 演进阶段）。当上游库升级时，可通过 `goairix upgrade` 与 `goairix stack deps sync` 平滑跟进。

## 2. CLI 界面与退出码契约

### 命令与标志
- 所有顶层命令与 `stack` 二级命令在 `v1.x` 内保持向后兼容，不删除、不静默改变已有必选参数位置与语义。
- 布尔参数统一支持 `--flag`、`--flag=true`、`--flag=false`（无效布尔值返回明确错误并以非零退出）。
- 全局语言开关支持 `--lang=en|zh` 或环境变量 `GOAIRIX_LANG=en|zh`；默认英文，不改变 `--json` 字段名。
- 所有人类可读日志/提示文本不作为稳定解析契约；自动化脚本请使用 `--json` 或 `--format json`。

### 进程退出码
| 退出码 | 含义 |
| --- | --- |
| `0` | 命令执行成功（对 `check` / `doctor` 表示全部必检项通过；`dev` / `stack up --watch` / `stack dash` / `stack web` 收到退出信号或 `q` 优雅结束亦返回 `0`） |
| `1` | 参数错误、执行失败、或 `check` / `doctor` 发现违规/缺失必选工具 |
| `130` | 非交互/进行中的命令被 `SIGINT` / `SIGTERM` 中途打断（`context.Canceled`） |

## 3. `--json` 输出契约

以下 16 个命令提供稳定机器可读 JSON 输出，且均由 `internal/cli/json_contract_test.go` 进行契约回归保护：

| 命令 | 顶层核心字段 |
| --- | --- |
| `goairix version --json` | `cli_version`, `go_version`, `vcs_revision`, `vcs_modified`, `template.{version,sha256,app_commit}` |
| `goairix doctor --json` | `ok`, `tools[].{name,required,ok,path,version,hint}` |
| `goairix context --json` | `mode`, `root`, `workspace_root`, `cli`, `workspace`, `service`, `warnings` |
| `goairix adopt --json` | `name`, `path`, `module`, `mode`, `config_file`, `app_name`, `components`, `supports_config_flag`, `supports_config_env`, `has_wire`, `has_ddd_layout`, `has_dockerfile`, `has_golangci`, `skill_installed`, `dry_run`, `warnings` |
| `goairix check --json` | `name`, `path`, `module`, `mode`（仅 `adopted` 时输出）, `template_version`, `latest_template`, `template_up_to_date`, `skill_status`, `hooks_configured`, `golangci_present`, `goairix_deps`, `ddd_violations`, `local_replace_violations`, `placeholder_deps` |
| `goairix proto status --json` | `alias`, `service_dir`, `api_module`, `latest_tag`, `latest_version`, `unreleased_commits`, `dirty` |
| `goairix build --json` | `mode`, `dry_run`, `targets[].{alias,app_name,dir,dockerfile,image,tag,platforms,push,output_path,build_args,secrets,ssh,command,built,duration_ms}` |
| `goairix stack context --json` | `mode`, `root`, `workspace_root`, `cli`, `workspace.{status,routes,check,proto,components,agent_docs}`, `warnings` |
| `goairix stack status --json` | `name`, `root`, `infra`, `gateway`, `services[]` |
| `goairix stack routes --json` | `workspace`, `gateway_enabled`, `gateway_listen`, `gateway_route_prefix`, `gateway_discovery`, `gateway_config_mode`, `http_routes[]`, `endpoints[]`, `grpc_edges[]` |
| `goairix stack check --json` | `workspace`, `services[]`, `dep_drifts[]` |
| `goairix stack proto status --json` | `workspace`, `go_work`, `providers[]`, `consumers[]` |
| `goairix stack go status --json` | `workspace`, `root`, `target_version`, `mode`, `active_version`, `active_root`, `ready`, `warning`, `private_sdks[]`, `services[]` |
| `goairix stack go list --json` | `target_version`, `active_root`, `private_sdks[]`, `local_sdks[]` |
| `goairix stack go env --format json` | `version`, `goroot`, `bin_dir`, `gotoolchain` |
| `goairix stack env <alias\|gateway> --format json` | `alias`, `work_dir`, `config_path`, `args`, `ports`, `listen`, `env` |
| `goairix stack build --json` | `mode`, `workspace`, `dry_run`, `targets[].{alias,app_name,dir,dockerfile,image,tag,platforms,push,output_path,build_args,secrets,ssh,command,built,duration_ms}` |

**兼容保证**：在 `v1.x` 内绝不删除或修改既有字段名称与数据类型；仅允许以向后兼容方式追加新字段（调用方应忽略未知字段）。

## 4. 配置文件与清单 Schema

### 服务锁文件：`.goairix.yaml`
- 当前版本：`schema_version: 1`。
- 标准托管服务（默认 `mode: managed`）记录服务名称、Go 模块路径、已启用组件集合及生成/上次升级所依据的模板包锁（`version` / `sha256` / `app_commit`）。
- 存量纳管服务（`goairix adopt` 生成，`mode: adopted`）省略模板包锁，支持 `stack`、`check`、`context`、`dev`、`gen`、`test`、`lint`、`build`，不支持基于模板锁的 `add` / `upgrade` / `module add`。
- `v1.x` 全系列保持读取与升级兼容。

### 多微服务工作区清单：`goairix.stack.yaml`
- 当前版本：`schemaVersion: 2`（本机原生开发工作区模式）。
- **从 `schemaVersion: 1`（容器化编排旧版）迁移至 `schemaVersion: 2`**：
  1. `v2` 本地开发（`stack up`）不再将业务服务或网关构建为 Docker 容器运行，而是直接在本机原生编译启动；旧版 `v1` 顶层 `registry` / `build` / `deploy` 字段已废弃。需要构建发布镜像时，使用 `v2` 的顶层 `image`（及可选的 `services.<alias>.image` / `gateway.image`）配合 `goairix stack build`。
  2. 将工作区 `schemaVersion` 更新为 `2`，按需在 `infra` 下声明本地单节点开发中间件（`etcd` / `postgres` / `mysql` / `redis` / `rabbitmq` / `minio`），或配置 `external: true` 连接团队共享实例。
  3. 业务服务在 `services.<alias>` 下保留 `path`（及可选 `repo`/`branch`）、`ports`、`route`、`configMode`、`database`、`overrideFile`、`image`（镜像构建覆盖）与静态模式下的 `grpcClients`。
  4. 推荐使用 `goairix stack init` 生成标准 `v2` 清单后，通过 `goairix stack service add <path>` 重新登记已有服务。

## 5. 模板升级与离线镜像保障

- `goairix add` 与 `goairix upgrade` 基于三方合并（`旧基线模板 -> 新模板` 与 `用户工作区改动`），不会无条件覆盖用户业务修改；遇到冲突文件时明确报错并保留工作区现场，绝不破坏未提交代码。
- 历史模板包下载强制校验 `SHA-256` 指纹与 HTTPS/安全主机策略；内网或受限环境可通过 `GOAIRIX_TEMPLATE_BASE_URL` 指定镜像目录（支持 `https://`、`http://127.0.0.1`、`http://localhost` 或 `file://` 本地目录）。

## 6. 支持平台与 Go 版本策略

- **官方构建与测试平台**：`darwin/amd64`、`darwin/arm64`、`linux/amd64`、`linux/arm64`、`windows/amd64`。
- **最低 Go 版本**：跟随 `goairix/app` 与本仓库 `go.mod`（当前为 **Go 1.26.11**）。当本机系统 Go 版本较低时，可使用 `GOTOOLCHAIN=go1.26.11` 或工作区私有 SDK（`.go/`）无缝运行。
