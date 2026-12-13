---
name: goairix-cli
description: 用 goairix CLI 创建 Go 服务、追加组件和 DDD 模块，或管理本地多微服务开发工作区（stack）。适用于服务登记、本机原生启动与秒级重启、IDE 断点调试与工作区状态查看。
---

# 使用 Goairix CLI

先看工作目录中的清单。在有 `.goairix.yaml` 的服务根目录追加组件和业务模块。在有 `goairix.stack.yaml`（`schemaVersion: 2`）的工作区根目录登记、同步、启动和调试多个微服务。即使服务位于工作区子目录，二者也是独立仓库。用 `goairix version [--json]` 核对本机 CLI 和内置模板版本，用 `goairix <子命令> --help` 查参数。中文提示使用 `--lang=zh` 或设置 `GOAIRIX_LANG=zh`。

## 创建或扩展服务

- 创建独立服务时，从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`，把示例 module 换成调用方指定的路径。创建独立服务及工作区服务时，省略 `--components` 等同于 `--components=base`（HTTP 和健康检查）；用 `--components=base,redis` 可再加 Redis；用 `--components=full` 可一次选中全部组件（与 `goairix/app` 的基础设施与协议布局一致）。目标目录须尚未存在。
- 追加组件时，在服务根目录运行 `goairix add health redis --dry-run` 查看变更，再去掉 `--dry-run` 执行。这里组件名用空格分隔。CLI 按项目记录的模板版本与 SHA-256 合并代码。遇到冲突时检查报告中的本地改动，保留 `.goairix.yaml` 的模板锁。
- 添加业务模块时，运行 `goairix module add user --dry-run`，确认后执行 `goairix module add user`。生成内容包括应用层、领域层、所选入口的适配器和 Wire provider，启用 `database` 组件时自动生成领域仓储接口、实体与 SQL 仓储实现（未启用 `database` 时可用 `--with-repo` 生成内存桩），并自动注册到 `internal/di/module.go`（默认尝试运行 `wire`，可用 `--no-wire` 跳过）。
- 新增 gRPC Proto 契约时，在启用了 `grpc-server` 的服务根目录运行 `goairix proto new invoice [--dry-run] [--no-gen]`，自动按 `buf` 规范生成 `.proto`、执行 `goairix gen` 并给出 `grpcClients` 绑定提示。
- 日常开发与规范命令：`goairix dev`（单服务本机热重载）、`goairix gen`（统一执行 Wire / Buf Proto 生成）、`goairix check [--staged] [--json]`（检查 DDD 分层红线与模板状态，`--staged` 仅查暂存区并已接入模板 `pre-commit` Hook）、`goairix doctor`（诊断工具链）、`goairix upgrade [--dry-run]`（安全三方升级框架层模板）。
- `new`、`add`、`upgrade`、`module add` 和 `proto new` 均支持 `--dry-run`。

## 管理本地多微服务开发工作区（stack）

从父目录运行 `goairix stack init shop`，然后进入 `shop/`。交互向导支持配置本地托管网关、单节点 `etcd`（及默认关闭的可选 `etcd-manager` UI）、可选开发中间件（`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`，含本地镜像或外部实例定制）、默认 Go 模块前缀与工作区 `GOPROXY`。

团队共用 Go 模块前缀或代理时，初始化可传 `--go-module-prefix example.com/team --go-proxy https://goproxy.cn,direct --infra etcd,postgres,redis,rabbitmq`，已有清单可在顶层设置 `goModulePrefix` 与 `goProxy`。此后运行 `goairix stack service new catalog` 即使用 `example.com/team/catalog`，显式传入 `--go-module` 可覆盖。

| 在工作区根目录要做的事 | 命令 |
| --- | --- |
| 复用本机已检出的外部服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在工作区中创建供团队检出的服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run` |
| 从清单移除服务登记（保留源码） | `goairix stack service remove catalog` |
| 拉齐清单中缺失的服务/网关仓库 | `goairix stack sync` |
| 本机启动、热重载控制台、重启、查状态/路由、看日志、停止 | `goairix stack up [--watch]`、`goairix stack dash`、`goairix stack restart <目标>`、`goairix stack status\|routes [--json]`、`goairix stack logs [目标]`、`goairix stack down [--clean]` |
| 一键生成 IDE 断点调试配置或输出调试环境变量 | `goairix stack ide <vscode\|goland\|all>`、`goairix stack env <别名\|gateway> [--format shell\|env\|json]` |
| 打开中间件/网关控制台或直连数据库/Redis 终端 | `goairix stack open [gateway\|etcd\|rabbitmq\|minio]`、`goairix stack shell <postgres\|mysql\|redis> [服务别名]` |
| 跨服务本地 `api` 契约链接/解除与查看（免手改 `go.mod` replace） | `goairix stack link [<调用方> <目标服务>] [--unlink]` |
| 跨服务批量测试、Lint、生成、巡检、模板升级与依赖对齐 | `goairix stack test\|lint\|gen [别名...]`、`goairix stack check [--json]`、`goairix stack upgrade [--dry-run]`、`goairix stack deps sync [--dry-run]` |

- 托管网关和业务服务均**本机原生编译运行**，统一使用 `127.0.0.1` 回环端口（自动分配并持久化在 `.goairix/ports.json`）。纯静态上游联调无需 Docker。
- 在 `infra` 下可按需开启轻量单节点开发中间件：`etcd`（含可选 `etcd-manager` UI 及 `uiImages.{backend,frontend}` 自定义镜像）、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`；均支持自定义 `image`、`port`、账号密码以及 `external: true` 连接已有外部实例。PostgreSQL / MySQL 就绪后自动按服务名建库并注入连接配置（`overrideFile` 始终优先）；`stack logs <中间件名>` 可查看容器日志。
- 启用 `configMode: etcd` 的服务（以及开启 `infra.etcd` 时默认采用 `configMode: etcd` 的托管网关）会在 `stack up` / `stack restart` 时自动将本地合成配置同步写入本地 etcd，修改服务 `configs/config.yaml` 或 `overrideFile` 后直接 `goairix stack restart <别名>` 即可生效。
- 需要在 IDE 中对单个服务打断点调试时，运行 `goairix stack up --exclude catalog` 启动其余服务与网关，再运行 `goairix stack env catalog` 获取 `-config` 与环境变量，在 IDE 中直接启动调试即可。
- 停止工作区使用 `goairix stack down`；需要清空本地中间件数据卷和 `.goairix/` 运行缓存时执行 `goairix stack down --clean`。

已有目录用 `goairix skill install` 安装本技能，升级可用 `goairix skill install --update`。完整选项见[使用手册](https://github.com/goairix/cli/blob/main/docs/user-guide.md)。
