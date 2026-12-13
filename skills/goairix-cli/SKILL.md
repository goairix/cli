---
name: goairix-cli
description: 用 goairix CLI 创建 Go 服务、追加组件和 DDD 模块，或管理本地多微服务开发工作区（stack）。适用于服务登记、零配置 gRPC 联调、本机原生启动与全屏控制台、IDE 断点调试与工作区拓扑维护。
---

# 使用 Goairix CLI

先看工作目录中的清单与说明。在有 `.goairix.yaml` 的服务根目录追加组件、业务模块和 Proto 契约（并遵循该服务目录内的 `AGENTS.md`）。在有 `goairix.stack.yaml`（`schemaVersion: 2`）的工作区根目录登记、同步、启动和调试多个微服务（先阅读工作区根目录的 `AGENTS.md` 掌握服务拓扑）。即使服务位于工作区子目录，二者也是独立 Git 仓库。用 `goairix version [--json]` 核对本机 CLI 和内置模板版本，用 `goairix <子命令> --help` 查参数。中文提示使用 `--lang=zh` 或设置 `GOAIRIX_LANG=zh`。

## 创建或扩展服务

- 创建独立服务时，从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`，把示例 module 换成调用方指定的路径。省略 `--components` 等同于 `--components=base`（HTTP 和健康检查）；用 `--components=base,redis` 可按需组合；用 `--components=full` 可一次选中全部组件（与 `goairix/app` 一致）。目标目录须尚未存在。新建服务会自动初始化 Git 仓库、安装 hooks，并在检测到本机 Git 身份时自动完成干净的首次提交（`chore(init): initialize <name> service`）。
- 追加组件时，在服务根目录运行 `goairix add health redis --dry-run` 查看变更，再去掉 `--dry-run` 执行。组件名用空格分隔。CLI 按项目记录的模板版本与 SHA-256 三方合并代码。遇到冲突时检查报告中的本地改动，保留 `.goairix.yaml` 的模板锁。
- 添加业务模块时，运行 `goairix module add user --dry-run`，确认后执行 `goairix module add user`。生成内容包括应用层、领域层、所选入口的适配器和 Wire provider，启用 `database` 组件时自动生成领域仓储接口、实体与 SQL 仓储实现（未启用 `database` 时可用 `--with-repo` 生成内存桩），并自动注册到 `internal/di/module.go`（默认运行 `wire`，可用 `--no-wire` 跳过）。
- Proto 契约管理（启用 `grpc-server` 的服务根目录）：`goairix proto new invoice [--dry-run] [--no-gen]` 按 `buf` 规范生成 `.proto` 并执行 `goairix gen`；`goairix proto status [--json]` 查看最新 `api/v*` 标签与未发布改动；`goairix proto release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]` 自动检查工作区干净、`buf lint` 与 `buf breaking` 后打 `api/vX.Y.Z` 附注标签。
- 日常开发与规范命令：`goairix dev`（单服务本机热重载）、`goairix gen`（先 Buf Proto 后 Wire 生成）、`make test`（在服务目录同时测试主模块与 `api/` 契约模块）、`goairix check [--staged] [--json]`（检查 DDD 分层红线、禁止服务 `go.mod` 跨仓库本地 `replace`、提醒 `v0.0.0` 开发占位及模板状态，`--staged` 已接入 `pre-commit` Hook）、`goairix doctor`（诊断工具链）、`goairix upgrade [--dry-run]`（安全三方升级框架层模板）。
- `new`、`add`、`upgrade`、`module add` 和 `proto new` 均支持 `--dry-run`。

## 管理本地多微服务开发工作区（stack）

从父目录运行 `goairix stack init shop`，然后进入 `shop/`。初始化会生成 `goairix.stack.yaml`、`.gitignore`、AI 技能以及工作区级 `AGENTS.md`（带 `<!-- goairix:topology:start -->` / `<!-- goairix:topology:end -->` 自动维护拓扑块）、`GEMINI.md`、`CLAUDE.md`（`@./AGENTS.md`）。

团队共用 Go 模块前缀、代理或开发中间件时，初始化可传 `--go-module-prefix example.com/team --go-proxy https://goproxy.cn,direct --infra etcd,postgres,redis,rabbitmq`，已有清单可在顶层设置 `goModulePrefix` 与 `goProxy`。此后运行 `goairix stack service new catalog` 即使用 `example.com/team/catalog`，显式传入 `--go-module` 可覆盖。

| 在工作区根目录要做的事 | 命令 |
| --- | --- |
| 复用本机已检出的外部服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在工作区中创建供团队检出的服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run` |
| 从清单移除服务登记（保留源码） | `goairix stack service remove catalog` |
| 拉齐缺失仓库、更新工作区 `go.work` 与 `AGENTS.md` 拓扑 | `goairix stack sync` |
| 本机启动、热重载控制台、全屏控制台、重启、查状态/路由、看日志、停止 | `goairix stack up [--watch]`、`goairix stack dash`、`goairix stack restart <目标>`、`goairix stack status\|routes [--json]`、`goairix stack logs [目标]`、`goairix stack down [--clean]` |
| 一键生成 IDE 断点调试配置（`--open` 自动打开）或输出环境变量 | `goairix stack ide <vscode\|goland\|all> [--open]`、`goairix stack env <别名\|gateway> [--format shell\|env\|json]` |
| 打开中间件/网关控制台或直连数据库/Redis 终端 | `goairix stack open [gateway\|etcd\|rabbitmq\|minio]`、`goairix stack shell <postgres\|mysql\|redis> [服务别名]` |
| 跨服务 `api` 契约关联/解绑（走工作区 `go.work`，不写 `replace`；静态直连加 `--static`） | `goairix stack link [<调用方> <目标服务>] [--static] [--unlink]` |
| 查看全工作区 Proto 契约版本状态 / 同步调用方 `go.mod` 到最新 `api/v*` 标签 | `goairix stack proto status [--json]`、`goairix stack proto sync [目标服务...] [--dry-run]` |
| 跨服务批量测试、Lint、生成、巡检、模板升级与依赖对齐 | `goairix stack test\|lint\|gen [别名...]`、`goairix stack check [--json]`、`goairix stack upgrade [--dry-run]`、`goairix stack deps sync [--dry-run]` |

- **本机原生运行**：托管网关和业务服务均在本机编译运行，统一使用 `127.0.0.1` 自动分配的稳定端口（持久化在 `.goairix/ports.json`）。纯静态上游联调无需 Docker。
- **可选单节点开发中间件**：在 `infra` 下按需开启 `etcd`（含可选 `etcd-manager` UI 及 `uiImages.{backend,frontend}` 自定义镜像）、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`；均支持自定义 `image`、`port`、账号密码及 `external: true` 连接已有外部实例。PostgreSQL / MySQL 就绪后自动按服务名建库并注入连接配置（`overrideFile` 始终优先）；`stack logs <中间件名>` 可查容器日志。
- **工作区 `go.work` + 零配置 gRPC 发现 + Proto 版本管理**：`stack` 自动在工作区根目录维护 `go.work`（已加入工作区 `.gitignore`），并在 `stack up / restart / test / env / ide` 时显式传入 `GOWORK=<workspace>/go.work`（绝不向服务 `go.mod` 写入跨仓库 `replace`）。通过 `goairix stack link <调用方> <目标服务>` 关联契约后，开启 `etcd` 时业务代码直接 `clients.Dial("<目标app名>.<Service>")` 即可零配置发现并复用 `rpc.ClientPool`；提测/发版前在提供方执行 `goairix proto release` 打 `api/vX.Y.Z` 标签，再在工作区运行 `goairix stack proto sync` 同步调用方 `go.mod`。
- **全屏控制台（`stack dash`）**：支持左侧服务/网关/中间件健康状态栏 + 右侧多标签页（日志/路由/配置与环境/中间件），支持 `/` 搜索、`E` 仅看错误、单服务 `r`/`u`/`x` 重启与启停、`o` 打开控制台、`w` 开关自动折行、`<`/`>` 水平滚动、`g`/`G` 首尾跳转，以及 `v` 一键调用 `$PAGER`（`less`）查看全量原始日志文件。
- **配置中心同步**：启用 `configMode: etcd` 的服务（及开启 `infra.etcd` 时的托管网关）在 `stack up` / `stack restart` 时自动把本地合成配置同步写入 etcd（路径 `/<workspace>/config/<alias>.yaml`），修改本地配置后 `goairix stack restart <别名>` 即可生效。
- **工作区拓扑自动同步**：`stack service new/add/remove`、`stack link` 与 `stack sync` 会自动刷新工作区根目录 `AGENTS.md` 中的拓扑标记块，且保留用户的自定义内容。
- **IDE 断点调试**：运行 `goairix stack ide goland --open`（或 `vscode`）生成调试配置（`.run/` 和 `.vscode/launch.json` 已自动加入工作区 `.gitignore`），配合 `goairix stack up --exclude catalog` 启动其余服务与网关即可在 IDE 直接命中断点。
- **停止与清理**：`goairix stack down` 停止全部进程与容器；`goairix stack down --clean` 同时清空本地中间件数据卷与 `.goairix/` 缓存。

已有目录用 `goairix skill install` 安装本技能，升级可用 `goairix skill install --update`。完整选项见[使用手册](https://github.com/goairix/cli/blob/main/docs/user-guide.md)。
