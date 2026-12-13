# Goairix CLI

[![Go](https://img.shields.io/badge/Go-1.26.11-00ADD8?logo=go)](go.mod)
[![GitHub Release](https://img.shields.io/github/v/release/goairix/cli)](https://github.com/goairix/cli/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

`goairix` 是 Goairix 生态的**本地开发 CLI 与多微服务工作区管理器**，围绕**开发便捷、规范落地、统一管理**设计。生成的服务项目与 [goairix/app](https://github.com/goairix/app) 的 DDD 分层、组件装配与编码规范严格对齐，初始业务包含可运行的 Hello 模块。

| 想做什么 | 使用的命令 |
| --- | --- |
| 创建服务，选择 HTTP、gRPC、MQ 等组件 | `goairix new` |
| 给已生成并修改过的服务安全追加组件 | `goairix add` |
| 将已有服务的框架层安全升级到最新对齐 `app` 的模板 | `goairix upgrade [--dry-run]` |
| 添加 DDD 业务模块（自动注册 DI，含仓储层生成 `--with-repo`） | `goairix module add` |
| 创建/查看/发布符合规范的 gRPC Proto 契约（含 `buf breaking` 检查与 `api/vX.Y.Z` 打标） | `goairix proto new\|status\|release` |
| 本机热重载运行当前服务 | `goairix dev` |
| 统一执行当前服务的 Wire 与 Proto 代码生成 | `goairix gen` |
| 检查 DDD 分层依赖红线（`--staged` 已接入 `pre-commit` Hook）、模板与规范状态 | `goairix check [--staged] [--json]` |
| 诊断本机开发工具链（Go / Git / wire / lint / buf / Docker） | `goairix doctor [--json]` |
| 初始化并管理本地多微服务开发工作区（清单、多仓库同步、本机联调） | `goairix stack` |
| 启动工作区（结束后展示摘要面板；`--watch` 开启热重载 + 彩色聚合日志快捷键控制台） | `goairix stack up` |
| 进入交互式全屏分栏控制台（实时日志折行/水平滚动/`v` 分页器、路由、配置、中间件、快捷启停） | `goairix stack dash` |
| 秒级重新编译并重启单个服务或托管网关 | `goairix stack restart <alias\|gateway>` |
| 一键生成 VS Code / GoLand 断点调试配置（`--open` 自动打开）或输出调试环境变量 | `goairix stack ide <vscode\|goland\|all> [--open]` / `goairix stack env` |
| 打开网关/中间件控制台（打印账号密码）或直连 `psql`/`mysql`/`redis-cli` | `goairix stack open` / `goairix stack shell` |
| 查看工作区完整 HTTP 路由映射、直连端口与 gRPC 调用拓扑 | `goairix stack routes [--json]` |
| 跨服务 `api` 契约一键关联/解绑（通过工作区 `go.work` 解析，不污染服务 `go.mod`） | `goairix stack link [<caller> <peer>] [--static] [--unlink]` |
| 查看全工作区 Proto 契约版本状态并一键同步调用方 `go.mod` 到最新 `api/v*` 标签 | `goairix stack proto status\|sync [--dry-run]` |
| 跨服务批量测试、Lint、代码生成、巡检、模板三方升级与 `goairix/*` 依赖版本对齐 | `goairix stack test\|lint\|gen\|check\|upgrade\|deps sync` |
| 查看工作区各服务运行状态、本地端口、路由与 Git 分支状态 | `goairix stack status [--json]` |
| 查看单服务、网关、本地中间件或聚合日志 | `goairix stack logs [target]` |
| 给已有项目安装或升级供 AI agent 使用的 [CLI 技能](skills/goairix-cli/SKILL.md) | `goairix skill install [--update]` |

## 单体服务

![greeter 的 HTTP 和可选 gRPC 入口共用一个用例。图中标出了进程边界、网关、仓储与消息中间件、etcd 配置与注册发现，以及日志与 OTLP 导出的路径。](docs/assets/monolith.svg)

快速开始只需选择 `http`（默认 `base` 包含 `http,health`）。直接请求 `GET /v1/hello` 时，Gin 处理器把姓名交给 `SayHello`，领域服务通过 Wire 注入的内存仓储读取模板。启用 `grpc-server` 后，gRPC 入口也调用同一用例。[快速开始](#快速开始)

## 本地多微服务工作区（Stack）

![网关转发 HTTP，order 通过 gRPC 调用 user，再发布 RabbitMQ 事件。图中展示了各服务在 etcd 注册和发现实例、读取配置，以及通过 trace_id 和 OTLP 关联跨服务遥测的路径。](docs/assets/microservices.svg)

每个业务服务保持独立 Git 仓库与 DDD 分层。在本地联调多个微服务时，使用 `goairix stack`（`schemaVersion: 2`）：

- **本机原生运行**：托管网关和各业务服务均直接在本机编译运行，统一使用 `127.0.0.1` 自动分配的稳定端口，秒级重载且天然支持 GoLand / VS Code 断点调试。
- **纯静态联调零 Docker 依赖，按需启用单节点开发中间件**：在 `goairix.stack.yaml` 的 `infra` 下可按需开启单节点本地容器（`etcd`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`，均默认关闭，支持自定义镜像与 `external: true` 连接已有外部实例）；PostgreSQL / MySQL 就绪后自动按服务名建库并注入连接配置；`etcd-manager` UI 默认关闭（`infra.etcd.ui: true` 开启）。
- **本地文件即真相**：修改服务本地配置或 `overrideFile` 后执行 `goairix stack restart <alias>` 即可生效（启用 etcd 配置模式时自动同步，托管网关在启用 etcd 时默认自动同步到配置中心）；工作区顶层支持统一配置 `goProxy`（`stack init --go-proxy`）。
- **工作区 `go.work` + Proto 契约版本闭环**：`stack link` 通过工作区根目录 `go.work`（已自动忽略）解析本地跨服务 `api/`，**绝不向服务 `go.mod` 写入跨仓库相对路径 `replace`**（`goairix check` 与 `pre-commit` 红线守卫）；提测/发版前通过 `goairix proto release`（自动 `buf lint` + `buf breaking` 校验并打 `api/vX.Y.Z` 标签）+ `goairix stack proto sync` 一键对齐调用方版本。
- **零配置 gRPC 服务发现**：开启本地 `etcd` 后，业务代码直接 `clients.Dial("<peer>.<Service>")` 即可基于 `rpc.ClientPool` 自动发现并缓存连接，无需手配 `grpcClients`（静态模式可传 `--static`）。
- **AI Agent 友好的工作区上下文**：`stack init` 自动生成工作区级 `AGENTS.md`（内置自动维护的服务拓扑块，不覆盖用户自定义说明）及 `GEMINI.md` / `CLAUDE.md`（`@./AGENTS.md`），并在 `stack service new/add/remove`、`stack link`、`stack sync` 时自动更新拓扑；新建服务自动完成干净的首次 Git 提交。

[本地多微服务工作区指南](docs/user-guide.md#本地多微服务工作区)

## 安装

在 macOS、Linux 或 Windows x64 上准备 Git（Windows 使用 Git for Windows），并将 Go 命令安装目录（`GOBIN` 或 `GOPATH/bin`）加入 `PATH`。源码安装和服务模板所需的最低 Go 版本是 1.26.11。终端默认使用旧版本时，可以只为安装命令指定 `GOTOOLCHAIN=go1.26.11`。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix help
```

也可直接从 [GitHub Releases](https://github.com/goairix/cli/releases) 下载对应平台的预编译二进制（`goairix-<os>-<arch>` / `goairix-windows-amd64.exe`），并通过 `SHA256SUMS` 或 `gh attestation verify goairix-<os>-<arch> --repo goairix/cli` 校验构建溯源。

默认使用英文提示。运行 `goairix --lang=zh new greeter` 可用中文向导选择组件，`goairix --lang=zh stack init shop` 可用中文初始化开发工作区，也可通过环境变量 `GOAIRIX_LANG=zh` 设为默认中文。`version`、`doctor`、`check`、`proto status`、`stack status`、`stack routes`、`stack check`、`stack proto status` 与 `stack env --format json` 均提供稳定 JSON 输出（见[兼容性与版本契约](docs/compatibility.md)）。

## 快速开始

创建服务时，省略 `--components` 会使用 `base`（包含 `http` 和 `health`）；传入 `--components full` 会一次启用全部组件（与 `goairix/app` 一致）。

```sh
goairix new greeter --go-module example.com/team/greeter
cd greeter
GOWORK=off go run .
```

在另一个终端请求 Hello 接口：

```sh
curl -sS 'http://127.0.0.1:8080/v1/hello?name=Goairix'
```

```json
{"code":200,"data":{"greeting":"Hello, Goairix!"},"message":"success","trace_id":"0123456789abcdef0123456789abcdef"}
```

## 文档与示例

- [zsh、Bash 和 PowerShell 命令补全](docs/user-guide.md#命令补全) · 启用 Tab 补全，列出子命令、组件和工作区服务。
- [CLI 使用手册](docs/user-guide.md) · 组件选择、已有项目扩展、DDD 模块、本地多微服务工作区和 IDE 断点调试。
- [兼容性与版本契约](docs/compatibility.md) · SemVer 1.x 承诺、退出码、`--json` 字段契约、清单迁移与模板升级保障。
- [变更日志](CHANGELOG.md) · 各版本功能演进与修复记录。
- [安全政策](SECURITY.md) · 漏洞报告渠道、SHA-256 与 GitHub 构建溯源校验指南。
- [example-order](https://github.com/goairix/example-order) · 从 HTTP 接收请求，通过 gRPC 调用下游服务。
- [example-user](https://github.com/goairix/example-user) · 提供 gRPC 服务，演示实例注册和健康检查。

## 参与贡献

欢迎提交 Issue 和 Pull Request。报告问题时请附上 `goairix version`、操作系统、复现命令和错误输出。[提交 Issue](https://github.com/goairix/cli/issues)

## 许可证

本项目采用 [MIT 许可证](LICENSE)。
