---
name: goairix-cli
description: 用 goairix CLI 创建 Go 服务、追加组件和 DDD 模块，或管理开发用 Docker Compose stack。适用于服务登记、按需重载、发布配置及排查配置是否生效、网关能否转发。
---

# 使用 Goairix CLI

先看工作目录中的清单。在有 `.goairix.yaml` 的服务根目录追加组件和业务模块。在有 `goairix.stack.yaml` 的 stack 根目录登记服务、部署和排查运行状态。即使服务位于 stack 子目录，二者也是独立仓库。用 `goairix version [--json]` 核对本机 CLI 和内置模板版本，用 `goairix <子命令> --help` 查参数。中文提示使用 `--lang=zh` 或设置 `GOAIRIX_LANG=zh`。

## 创建或扩展服务

- 创建独立服务时，从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`，把示例 module 换成调用方指定的路径。创建独立服务及 stack 服务时，省略 `--components` 等同于 `--components=base`（HTTP 和健康检查）；用 `--components=base,redis` 可再加 Redis；用 `--components=full` 可一次选中全部组件（与 `goairix/app` 的基础设施与协议布局一致）。目标目录须尚未存在。
- 追加组件时，在服务根目录运行 `goairix add health redis --dry-run` 查看变更，再去掉 `--dry-run` 执行。这里组件名用空格分隔。CLI 按项目记录的模板版本与 SHA-256 合并代码。遇到冲突时检查报告中的本地改动，保留 `.goairix.yaml` 的模板锁。
- 添加业务模块时，运行 `goairix module add user --dry-run`，确认后执行 `goairix module add user`。生成内容包括应用层、领域层、所选入口的适配器和 Wire provider。需要对外提供用例时，在当前模板的 `internal/di/module.go` 中将 `modules.UserModuleSet` 加入 `ModulesSet`，接入对应处理器并注册路由或 RPC 方法，再运行 `make wire` 和 `make test`。旧项目按其锁定模板的实际布局接入。`make test` 会关闭 Go workspace，选择了 `grpc-server` 时会分别测试 `api/` 契约模块和服务主模块。
- `new`、`add` 和 `module add` 均支持 `--dry-run`。服务的 HTTP 监听与接入网关有各自的开关。服务间 gRPC 直连，选择 `registry` 时同时选择 `grpc-server` 或 `grpc-client`。

## 管理开发 stack

从父目录运行 `goairix stack init shop`，然后进入 `shop/`。在交互向导中选择接入已有网关和 etcd，或交给 stack 托管。非交互调用生成最小清单。要运行下面的配置发布示例，先在向导或 `goairix.stack.yaml` 中配置 `configCenter.backend` 和 `configCenter.keyPrefix`。

团队共用 Go 模块前缀时，初始化可传 `--go-module-prefix example.com/team`，已有 stack 可在清单顶层设置 `goModulePrefix`。此后运行 `goairix stack service new catalog` 即使用 `example.com/team/catalog`，显式传入 `--go-module` 可覆盖。

| 在 stack 根目录要做的事 | 命令 |
| --- | --- |
| 复用本机已检出的外部服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在 stack 中创建供团队检出的服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run` |
| 查看清单、源码位置和绑定 | `goairix stack plan [--json]` |
| 部署、查看状态、查看日志、停止 | `goairix stack up`、`goairix stack status [--json]`、`goairix stack logs <目标>`、`goairix stack down` |

`service add` 和 `service new` 会根据现有 stack 与服务组件推导配置 key、HTTP 路由和 gRPC 注册绑定。核对预览后去掉 `--dry-run`。再次登记已有服务会沿用原绑定。要调整绑定，编辑 stack 清单并运行 `goairix stack plan`。业务 HTTP 默认仅在容器网络内访问。本机直连调试或接入外部静态网关时，用 `services.<别名>.http.publish` 发布调用方可达的地址。托管网关的宿主机入口由 `gateway.listen` 控制。

团队共享 `catalog` 时，将示例仓库地址、Go 模块名和分支替换为实际值。新服务在 `shop/catalog/` 有独立 Git 仓库。部署仓库记录 `goairix.stack.yaml` 和部署生成的 `goairix.stack.lock`。服务源码发布到指定分支后，其他开发者执行 `goairix stack up` 会自动克隆缺失的 `catalog/`，已有检出沿用本地修改。如果已有服务仓库要支持自动克隆，先检出到 stack 内，再用 `goairix stack service add ./catalog --repo https://github.com/YOUR-ORG/catalog.git --branch main` 登记。上例的外部目录 `../greeter` 由各开发者自行检出。

非交互运行 `stack service new` 时，CLI 在 stack 根目录的 `.go/` 安装并复用所需的最低 Go 版本。交互运行时可以选择已有的同版本或更高版本 SDK。网络需要代理时，把 `HTTPS_PROXY` 传给本次命令。

首次分配托管 etcd 卷，或明确要在已清空的 Docker 引擎上重新部署时，使用 `goairix stack up --bootstrap`。重新初始化要求当前引擎上该 stack 的容器和托管卷都已清空。只丢失部分卷时应恢复原卷。新集群从项目配置初始化，旧 etcd 中单独修改的值需从备份恢复。日常启动用 `goairix stack up`，`goairix stack down` 会保留数据卷。终端会显示启停进度。脚本重定向标准输出时以退出码判断成功，失败原因见标准错误。要读取部署报告，使用 `goairix stack status`。

## 让改动生效

| 已部署的 stack 改了什么 | 从 stack 根目录执行 |
| --- | --- |
| 某个服务的 Go 代码或文件模式的配置 | 完成一批编辑后运行一次 `goairix stack dev catalog`。它只处理这个服务，输入相同会复用运行中的容器。 |
| 托管网关的源码或文件模式的 `gateway.yaml` | 运行 `goairix stack dev gateway`。 |
| 服务绑定、端口映射或部署拓扑 | 先用 `goairix stack plan` 核对，再用 `goairix stack up` 应用。 |
| etcd 中的业务配置或托管网关配置 | 核对目标 key，按下节发布完整文档，再检查进程的采纳回执。 |

### 发布配置并验证

1. 用 `goairix stack plan` 核对服务的 `configKey` 或托管网关的 `gateway.configFrom.key`。首次部署会初始化缺失的配置，后续以远端文档为准。网关 key 保存整份 `gateway.yaml`。改动 stack 路由时同步该文档的 `routes` 并保留鉴权策略。采用静态上游时，服务容器端口变更也要同步。外部网关由其维护方发布，stack 只读校验。
2. 日常修改以该 key 当前的完整 YAML 为底稿，可直接运行 `goairix stack config get catalog --out local/catalog.yaml` 拉取远端现值。启动提示配置不完整时，可用 `goairix stack config render catalog --out local/catalog.base.yaml` 离线生成本地装配结果。父目录须已存在，目标文件须为新文件（`get` 覆盖已有文件需加 `--force`）。对照远端现值合并业务字段和网关策略，保留远端定制。
3. 准备好整份文档后可先运行 `goairix stack config diff catalog --file local/catalog.yaml` 预览差异，再执行 `goairix stack config publish catalog --file local/catalog.yaml`。托管网关使用 `goairix stack config publish gateway --file local/gateway.yaml`。命令打印预览后直接按修订号写入，整份替换该 key。只需查看本地配置时用 `render`。若遇并发修改，重新读取远端现值并合并后再发布。
4. 用 `goairix stack status --lang=zh` 检查进程配置。显示“已采纳最新版本”才确认进程已应用当前 key 的修订。“待采纳”可稍后复查。“更新被拒绝”需检查目标服务日志并修正配置。“需要重启”则安排目标进程重启后复查。若只有启动配置来源，或无法读取 key 的当前修订号，报告里应注明最新版本仍待验证。

排查网关转发时，监听端口和注册记录只能验证各自环节。要验证请求确实到了目标服务，在该服务的 `http.probe` 中用 `path` 指定真实的只读接口，用 `contains` 指定可识别上游的响应内容。应用清单后查看 `stack status` 的转发结果。托管网关的探测路径从服务路由前缀写起，全局 `server.route_prefix` 由 CLI 拼接。

已有目录用 `goairix skill install` 安装本技能。同名文件内容不同时，CLI 会保留项目副本。升级 CLI 后可用 `skill_dir=$(mktemp -d)` 和 `goairix skill install --dir "$skill_dir"` 取出新版，对照两处的 `.agents/skills/goairix-cli/SKILL.md` 合并项目定制。完整选项见[使用手册](https://github.com/goairix/cli/blob/main/docs/user-guide.md)。
