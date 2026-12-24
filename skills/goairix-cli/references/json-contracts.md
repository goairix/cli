# JSON 契约、退出码与故障排查决策表

用自动化解析 CLI 输出或快速定位错误根因时查阅本文件。

## 目录
- [进程退出码契约](#进程退出码契约)
- [16 个机器可读 JSON 输出契约](#16-个机器可读-json-输出契约)
- [常见故障排查决策表](#常见故障排查决策表)

---

## 进程退出码契约

| 退出码 | 含义 | Agent 处理建议 |
| --- | --- | --- |
| `0` | 命令成功（`check` / `doctor` 表示全部必检项通过） | 直接进入下一步 |
| `1` | 参数错误、执行失败，或 `check` / `doctor` 发现违规 / 缺失必选工具 | 对 `--json` 命令，**stdout 仍包含完整合法 JSON**，先解析 JSON 再给出修复动作 |
| `130` | 被 `SIGINT` / `SIGTERM` 中途打断 | 检查是否超时或误触阻塞命令 |

> 在 `v1.x` 生命周期内，以下 16 个命令的既有 JSON 字段名与类型由 `internal/cli/json_contract_test.go` 契约锁保护，只增不删。

---

## 16 个机器可读 JSON 输出契约

| 命令 | 核心顶层与子字段 | 典型用途 |
| --- | --- | --- |
| `goairix context --json` | `mode` (`workspace`\|`service`\|`empty`), `root`, `workspace_root`, `cli.{cli_version,template_version,app_commit}`, `workspace` / `service`, `warnings[]` | **Agent 首步全局快照** |
| `goairix stack context --json` | 同上，强制 `mode == "workspace"`，`workspace.{status,routes,check,proto,components,agent_docs}` | 工作区完整上下文 |
| `goairix version --json` | `cli_version`, `go_version`, `vcs_revision`, `vcs_modified`, `template.{version,sha256,app_commit}` | 核对 CLI 与模板版本 |
| `goairix doctor --json` | `ok`, `tools[].{name,required,ok,path,version,hint}` | 定位缺失或 Go 版本过低的工具 |
| `goairix adopt --json` | `name`, `path`, `module`, `mode`, `config_file`, `app_name`, `components[]`, `supports_config_flag`, `supports_config_env`, `has_wire`, `has_ddd_layout`, `has_dockerfile`, `has_golangci`, `skill_installed`, `dry_run`, `warnings[]` | 纳管已有存量服务并探测配置与组件能力 |
| `goairix check --json` | `name`, `path`, `module`, `mode`, `template_version`, `latest_template`, `template_up_to_date`, `staged_only`, `skill_status`, `hooks_configured`, `golangci_present`, `goairix_deps`, `ddd_violations[]`, `local_replace_violations[]`, `placeholder_deps[]` | 单服务 DDD 与规范门禁 |
| `goairix stack check --json` | `workspace`, `services[]`（每项同 `check --json` 加 `alias`）, `dep_drifts[].{module,versions}`, `shared_database_warnings[]` | 全工作区规范与依赖漂移体检 |
| `goairix stack status --json` | `name`, `root`, `infra`, `gateway.{path,listen,discovery,config_mode,running,ready,pid,pending_clone,git_branch,git_dirty}`, `services[].{alias,app_name,path,module,running,ready,pid,pending_clone,config_mode,route,ports,git_branch,git_dirty}` | 查运行状态、PID、端口与 Git 脏状态 |
| `goairix stack routes --json` | `workspace`, `gateway_enabled`, `gateway_listen`, `gateway_route_prefix`, `gateway_discovery`, `gateway_config_mode`, `http_routes[].{prefix,service,app_name,strip_prefix,gateway_url,upstream}`, `endpoints[].{alias,app_name,http,grpc,websocket,health}`, `grpc_edges[].{from,key,to,endpoint}` | 查 HTTP 路由与 gRPC 拓扑 |
| `goairix proto status --json` | `alias`, `service_dir`, `api_module`, `latest_tag`, `latest_version`, `unreleased_commits`, `dirty` | 查单服务契约待发版状态 |
| `goairix stack proto status --json` | `workspace`, `go_work`, `providers[]`, `consumers[].{caller,peer,module,current_version,latest_version,has_legacy_replace,status}` | 查全工作区契约对齐状态 |
| `goairix stack env <alias\|gateway> --format json` | `alias`, `work_dir`, `config_path`, `args[]`, `ports.{http,grpc,ws,health}`, `listen`, `env{}` | 查运行时合成配置与环境变量 |
| `goairix stack go status --json` | `workspace`, `root`, `target_version`, `mode`, `active_version`, `active_root`, `ready`, `warning`, `private_sdks[]`, `services[].{alias,path,go_root}` | 查工作区与各服务 Go SDK 绑定 |
| `goairix stack go list --json` | `target_version`, `active_root`, `private_sdks[]`, `local_sdks[]` | 列出可切换的私有与本机 Go SDK |
| `goairix stack go env --format json` | `version`, `goroot`, `bin_dir`, `gotoolchain` | 获取工作区 Go SDK 环境变量 |
| `goairix build --json` | `mode` (`service`), `dry_run`, `targets[].{alias,app_name,dir,dockerfile,image,tag,platforms[],push,output_path,build_args{},secrets[],ssh[],command[],built,duration_ms}` | 校验单服务镜像构建计划与命令 |
| `goairix stack build --json` | `mode` (`workspace`), `workspace`, `dry_run`, `targets[]`（同上） | 校验工作区批量镜像构建计划 |

---

## 常见故障排查决策表

| 症状 / 典型报错 | 根因 | 精准修复方案 |
| --- | --- | --- |
| `goairix add health,redis` 报 `unknown component` | `add` 用空格分隔，不是逗号 | 改为 `goairix add health redis` |
| `non-interactive creation requires --go-module` | 无 TTY 下未提供模块路径（或工作区未配 `goModulePrefix`） | 显式传入 `--go-module <path>` |
| `registry requires one of grpc-client, grpc-server` | 单独启用了 `registry` 但无 gRPC 组件 | 同时选中 `grpc-server` 或 `grpc-client`（或用 `grpc` 简写） |
| `--database requires the database component` / `requires postgres or mysql` | 传入了 `--database` 但未启用对应组件/中间件 | `new`/`service new` 中加上 `database` 组件；`stack init` 中 `--infra` 加上 `postgres` 或 `mysql` |
| `goairix check` / `pre-commit` 报 `Forbidden cross-repo local replace` | 服务 `go.mod` 中手写了 `replace ... => ../other/api` | 删除跨仓库 `replace`，改在工作区根目录执行 `goairix stack link <caller> <peer>`（走工作区 `go.work`） |
| `goairix check` 报 `DDD boundary violations` | `domain` 导入了外层或 gin/gorm/grpc 等框架，或 `interfaces`/`application` 直接导入 `infrastructure/persistence` | 将外部依赖抽象为 `domain/<域>/repository` 或 `port` 接口，实现放到 `infrastructure/`，由 `internal/di/` 注入 |
| `pre-commit` 卡在 `shadow` 或 `golangci-lint` 版本不兼容 | 分析工具使用低于目标 Go 版本的编译器构建 | 先跑 `goairix doctor --json` 看 `hint`，按提示执行 `GOTOOLCHAIN=go1.26.11 go install ...` 或 `make init` |
| 改了服务 `configs/config.yaml`，但 `stack restart` 后配置未生效 | `configMode: etcd` 只增量补齐 etcd 中不存在的 Key，不覆盖已有值 | 在 etcd / `etcd-manager` 中删除对应 Key 后再 `goairix stack restart <alias>`，或 `goairix stack down --clean && goairix stack up` |
| `goairix proto release` 报 `api/ has uncommitted changes` | `.proto` 或生成的 `.pb.go` 尚未提交 | 先跑 `goairix gen` 确保生成物最新并 `git add api && git commit`，再执行 `goairix proto release` |
| `goairix proto release` 报 `breaking proto changes detected` | 相对上一个 `api/v*` 标签存在破坏性变更 | 若确需破坏性升级，使用 `goairix proto release major`（或仅在受控场景传 `--skip-breaking`） |
| `goairix build` / `stack build` 多架构报必须 `--push` 或 `--output` | Docker 本地 daemon 无法 `--load` 多架构镜像列表 | 加上 `--push` 推送仓库，或 `--output ./dist/images` 导出 OCI tar |
| `goairix.stack.yaml` 中 `image.tag: {datetime}` 报 YAML 解析错 | YAML 将 `{` 开头解析为映射对象 | 给含 `{` 开头的标签模板加双引号：`tag: "{datetime}"` |
| 内网 `goairix upgrade` / `add` 拉取历史模板包超时 | 无法直连 `github.com` | 设置 `GOAIRIX_TEMPLATE_BASE_URL=https://mirror.corp/goairix/`（或本机 `http://127.0.0.1:...`），按 `<base>/<version>/goairix-templates.zip` 托管 |
| 独立服务内 `go test ./...` 报找不到工作区外模块或受上层 `go.work` 影响 | 祖先目录存在无关 `go.work` | 独立仓库命令加 `GOWORK=off`（或运行服务 `Makefile` 目标）；在 stack 工作区内优先用 `goairix stack test <alias>` |
| `goairix add` / `upgrade` 报三方合并冲突 | 本地手工修改了模板管理的同一行 | CLI 已安全保留工作区现场未破坏改动；先检查 `--dry-run` 输出的冲突文件并提交/整理本地变更后再重试 |
| `goairix stack check` 提示 `skill_status: outdated` | 项目内 `.agents/skills/goairix-cli/` 落后于当前 CLI 版本 | 在对应服务或工作区根目录运行 `goairix skill install --update` |
