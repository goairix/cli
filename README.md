# Goairix CLI

[![Go](https://img.shields.io/badge/Go-1.26.11-00ADD8?logo=go)](go.mod)
[![GitHub Release](https://img.shields.io/github/v/release/goairix/cli)](https://github.com/goairix/cli/releases)
[![Platforms](https://img.shields.io/badge/Platforms-macOS%20%7C%20Linux%20%7C%20Windows%20x64-4c1)](docs/compatibility.md#6-支持平台与-go-版本策略)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

`goairix` 是 Goairix 微服务生态的**本地开发 CLI、多微服务工作区编排器与架构治理工具**。它与 [goairix/app](https://github.com/goairix/app) 的 DDD 分层、组件装配及工程规范严格对齐，围绕**开发便捷、规范落地、统一管理、AI Agent 友好**四大目标设计。

---

## 核心能力

- **安全演进的 DDD 服务脚手架**：`new` 一键生成可运行的 DDD 服务（内置 Hello 业务与完整测试）；`add` / `upgrade` 基于 `.goairix.yaml` 模板锁执行**三方安全合并**，持续追加组件或升级框架层而不覆盖业务改动；`module add` 自动生成分层代码、仓储与 Wire 装配。
- **本机原生多微服务工作区（`stack`，`schemaVersion: 2`）**：托管网关与业务服务均直接在本机编译运行，秒级热重载并天然支持 VS Code / GoLand 断点调试。纯静态联调**零 Docker 依赖**；按需开启单节点本地开发中间件（`etcd`、`postgres`、`mysql`、`redis`、`rabbitmq`、`minio`，亦支持 `external: true` 连接团队实例），自动建库、注入连接配置与同步配置中心。
- **架构红线与契约版本闭环**：`stack link` 通过工作区 `go.work` 接管跨服务 `api/` 本地联调（**绝不污染服务 `go.mod`**）；`goairix check [--staged]` 守卫 DDD 分层边界与本地 `replace` 红线；`proto new|status|release` + `stack proto sync` 打通 `buf lint` / `buf breaking` / `api/vX.Y.Z` 发版与消费方升级。
- **为 AI Agent 而生**：内置单次聚合上下文快照（`goairix context --json`）、自动维护拓扑的工作区 `AGENTS.md` / `CLAUDE.md` / `GEMINI.md`、任务剧本型 [AI 技能](skills/goairix-cli/SKILL.md) 以及 16 个契约锁定的 `--json` 输出命令。

---

## 安装与校验

支持 **macOS（amd64 / arm64）**、**Linux（amd64 / arm64）** 与 **Windows x64**，需准备 Git（Windows 使用 Git for Windows）。

### 方式一：通过 Go 安装（推荐开发者）

源码安装与生成服务模板的最低 Go 版本为 **1.26.11**（终端默认 Go 版本较低时可为安装命令指定 `GOTOOLCHAIN=go1.26.11`）：

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix version
```

### 方式二：下载 GitHub Release 预编译二进制

从 [GitHub Releases](https://github.com/goairix/cli/releases) 下载对应平台的 `goairix-<os>-<arch>`（Windows 为 `goairix-windows-amd64.exe`），加入 `PATH` 并校验完整性与 SLSA 构建溯源：

```sh
sha256sum -c --ignore-missing SHA256SUMS
gh attestation verify goairix-<os>-<arch> --repo goairix/cli
```

> 默认输出英文提示；传入 `--lang=zh` 或设置 `GOAIRIX_LANG=zh` 可切换中文（不影响 `--json` 字段名）。运行 `goairix doctor` 可一键诊断本机 Go / Git / wire / golangci-lint / buf / Docker 环境。

---

## 快速开始

### 路线一：1 分钟启动单体 DDD 服务

省略 `--components` 默认选择 `base`（`http,health`）；传入 `--components full` 一次启用全部组件（与 `goairix/app` 一致）。

```sh
goairix new greeter --go-module example.com/team/greeter
cd greeter
goairix dev
```

在另一个终端验证接口：

```sh
curl -sS 'http://127.0.0.1:8080/v1/hello?name=Goairix'
```

```json
{"code":200,"data":{"greeting":"Hello, Goairix!"},"message":"success","trace_id":"0123456789abcdef0123456789abcdef"}
```

![greeter 单体 DDD 服务架构：默认 base 启用 HTTP 与健康检查，可选 gRPC/WebSocket 复用同一用例，按需装配 database/redis/mq/storage/etcd 与可观测性。](docs/assets/monolith.svg)

### 路线二：3 分钟搭建本地多微服务工作区（Stack）

每个业务服务保持独立 Git 仓库，工作区通过 `goairix.stack.yaml` 统一编排本机进程、托管网关与按需中间件：

```sh
# 1. 初始化工作区（按需开启本地 etcd / postgres / redis / rabbitmq / minio）
goairix stack init shop --go-module-prefix example.com/shop --infra etcd
cd shop

# 2. 创建两个微服务并通过工作区 go.work 零侵入关联契约
goairix stack service new user  --components http,grpc-server,gateway,registry,config-center,health
goairix stack service new order --components http,grpc-client,gateway,registry,config-center,health
goairix stack link order user

# 3. 本机一键启动（开启 etcd 时 order 直接 clients.Dial("user.HelloService") 零配置发现）
goairix stack up
goairix stack routes          # 查看网关 HTTP 路由表与 gRPC 调用拓扑
goairix stack dash            # 进入交互式全屏控制台（日志/路由/配置/快捷启停）
goairix stack web             # 启动内置本地 Web 管理控制台（浏览器可视化总览/SSE 日志/拓扑/巡检）
```

> 想要 IDE 断点调试单个服务？运行 `goairix stack ide goland --open`（或 `vscode`），再用 `goairix stack up --exclude order` 启动其余服务，即可在 IDE 直接命中断点。

![goairix stack (schemaVersion: 2) 本地多微服务工作区架构：托管网关与业务服务本机原生运行，通过 go.work 零 replace 关联契约、etcd 零配置 gRPC 发现与配置同步，按需启用单节点开发中间件，并提供 stack dash、IDE 调试与 AI Agent 上下文快照。](docs/assets/microservices.svg)

---

## 为 AI Agent 开发优化

`goairix` 将人类开发者与 AI 编码助手（Claude Code、Cursor、Codex、Gemini CLI、Antigravity 等）视为同等一等公民：

- **单次全局只读快照**：在工作区或单服务目录运行 `goairix context --json`（或 `goairix stack context --json`），一次工具调用即可拿到运行状态、端口、HTTP 路由、gRPC 调用边、各服务组件清单、Proto 契约版本、DDD/依赖漂移告警与 Agent 文档状态。
- **自动维护的上下文文档**：`stack init` 自动生成工作区级 `AGENTS.md`（内置自动刷新的服务拓扑块，绝不覆盖自定义内容）与 `CLAUDE.md` / `GEMINI.md`（`@./AGENTS.md`），并在 `service new/add/remove`、`link`、`sync` 时持续同步。
- **开箱即用的 Agent 技能**：新建服务与工作区自动安装 [.agents/skills/goairix-cli/](skills/goairix-cli/SKILL.md)（精炼主指南 + `references/` 渐进式参考手册，内置非交互防阻塞红线、高频踩坑避险与 8 套端到端任务剧本）；已有项目可执行 `goairix skill install --update` 同步最新技能。
- **稳定机器可读契约**：全部 16 个 `--json` 命令受 `json_contract_test.go` 契约锁保护；变更类命令均支持 `--dry-run` 预检与统一的 `--flag=true|false` 布尔解析。

---

## 命令速查

<details open>
<summary><b>单服务脚手架与日常开发</b></summary>

| 命令 | 用途 |
| --- | --- |
| `goairix new <name> --go-module <mod> [--components <list>]` | 创建服务（默认 `base`，全量 `full`；自动初始化 Git 与首次提交） |
| `goairix add <component...> [--dry-run]` | 为已有服务三方安全追加组件（自动兼容工作区 `go.work` 联调） |
| `goairix upgrade [--dry-run]` | 将框架层与规范文件安全三方升级到最新模板（支持 `GOAIRIX_TEMPLATE_BASE_URL` 离线镜像） |
| `goairix module add <name> [--with-repo] [--dry-run]` | 生成 DDD 业务模块与仓储层，并自动注册到 Wire DI |
| `goairix proto new\|status\|release` | 创建 Proto 契约、查看未发布改动、`buf breaking` 校验并打 `api/vX.Y.Z` 标签 |
| `goairix dev` / `goairix gen` | 本机热重载运行当前服务 / 统一执行 Buf Proto 与 Wire 代码生成 |
| `goairix build [--tag] [--platform] [--builder-image] [--runtime-image] [--alpine-mirror] [--push] [--output] [--dry-run] [--json]` | 构建当前服务的 Docker / OCI 镜像（默认本机架构，支持单/多架构 Buildx 与私有仓库基础镜像覆盖） |
| `goairix check [--staged] [--json]` | 检查 DDD 分层依赖红线、禁止跨仓库 `replace` 与模板状态 |
| `goairix doctor [--json]` / `goairix context [--json]` | 诊断工具链环境 / 输出当前服务或工作区聚合只读上下文快照 |

</details>

<details>
<summary><b>多微服务工作区（<code>goairix stack</code>）</b></summary>

| 命令 | 用途 |
| --- | --- |
| `stack init <name> [--go-version] [--go] [--go-module-prefix] [--go-proxy] [--infra] [--database]` | 初始化 `schemaVersion: 2` 本地多微服务开发工作区（支持指定 Go 版本与共享库） |
| `stack go [status\|list\|use\|install\|env\|clean]` | 查看、下载、切换或清理工作区 Go SDK（`.go/` 私有或本机路径），同步各服务绑定 |
| `stack service add\|new\|remove` / `stack gateway add\|remove` / `stack sync [--no-go]` | 登记/新建/移除服务、启用/移除托管网关（默认前缀 `/v1`），或拉齐缺失仓库、Go SDK、`go.work` 与 `AGENTS.md` |
| `stack up [alias...] [--exclude] [--watch]` / `stack down [--clean]` | 启动/热重载/停止工作区与本地中间件（`--clean` 同时清理本地数据卷） |
| `stack restart <alias\|gateway>` / `stack logs [target] [--tail N]` | 秒级重编重启单个目标 / 查看服务、网关或中间件日志 |
| `stack dash [alias...]` | 进入交互式全屏分栏控制台（搜索、折行、水平滚动、`v` 分页、快捷启停） |
| `stack web [--listen <addr>] [--no-browser]` | 启动内置本地 Web 管理台（服务启停、SSE 实时日志、SVG 拓扑、中间件、环境变量与巡检） |
| `stack status\|routes\|context [--json]` | 查看运行状态与端口、HTTP/gRPC 拓扑，或一次获取完整只读快照 |
| `stack ide <vscode\|goland\|all> [--open]` / `stack env <target>` | 一键生成 IDE 断点调试配置或导出运行环境变量 |
| `stack open [target] [--no-browser]` / `stack shell <mw> [alias]` | 打开网关/中间件控制台（打印默认凭证）或直连 `psql` / `mysql` / `redis-cli` |
| `stack link [<caller> <peer>] [--static] [--unlink]` | 通过工作区 `go.work` 关联/解绑跨服务 `api/` 契约 |
| `stack proto status\|sync [--dry-run]` | 查看全工作区 Proto 契约状态并同步调用方 `go.mod` 版本 |
| `stack test\|lint\|gen\|check\|upgrade\|deps sync` | 跨服务批量测试、Lint、代码生成、巡检、模板升级与 `goairix/*` 依赖对齐 |
| `stack build [alias...] [--tag] [--platform] [--builder-image] [--runtime-image] [--alpine-mirror] [--push] [--output] [--dry-run] [--json]` | 批量或按服务/网关构建容器镜像（读取 `goairix.stack.yaml` 的 `image` 格式、架构与私有基础镜像配置） |

</details>

---

## 文档与示例

- [CLI 使用手册](docs/user-guide.md) · 组件详解、DDD 模块扩展、多微服务工作区、容器镜像构建、本地中间件、IDE 断点调试与 [Shell 命令补全](docs/user-guide.md#命令补全)。
- [工作区完整配置参考](docs/goairix.stack.example.yaml) · `goairix.stack.yaml`（`schemaVersion: 2`）全字段注释示例（容器镜像格式与私有基础镜像、本地/外部中间件、共享库与单服务覆盖、网关与 gRPC 绑定）。
- [兼容性与版本契约](docs/compatibility.md) · SemVer 1.x 承诺、退出码、16 个 `--json` 字段契约、清单 `v1 -> v2` 迁移与模板升级保障。
- [AI Agent CLI 技能](skills/goairix-cli/SKILL.md) · 渐进式披露结构（`SKILL.md` + `references/`）、非交互安全红线与 8 套端到端任务剧本（`goairix skill install --update` 安装/更新）。
- [变更日志](CHANGELOG.md) · 各版本功能演进与缺陷修复记录。
- [安全政策](SECURITY.md) · 私密漏洞报告渠道、SHA-256 与 GitHub 构建溯源校验指南。
- [example-order](https://github.com/goairix/example-order) & [example-user](https://github.com/goairix/example-user) · 跨服务 HTTP → gRPC 联调参考仓库。

## 参与贡献

欢迎提交 Issue 和 Pull Request！贡献代码前请阅读 [贡献指南](CONTRIBUTING.md) 与 [开发规范（AGENTS.md）](AGENTS.md)，并遵循 [行为准则](CODE_OF_CONDUCT.md)。报告问题时请附上 `goairix version --json`、操作系统、复现命令和错误输出：[提交 Issue](https://github.com/goairix/cli/issues/new/choose)。

## 许可证

本项目采用 [MIT 许可证](LICENSE)。
