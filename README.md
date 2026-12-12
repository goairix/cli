# Goairix CLI

[![Go](https://img.shields.io/badge/Go-1.26.11-00ADD8?logo=go)](go.mod)
[![GitHub Release](https://img.shields.io/github/v/release/goairix/cli)](https://github.com/goairix/cli/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

用 `goairix` 创建一个可以独立运行的 Go 服务，也可以用它把多个服务部署到同一个 Docker Compose 环境。生成的项目沿用 [goairix/app](https://github.com/goairix/app) 的 DDD 分层和 Wire 装配，初始业务只有一个可运行的 Hello 模块。

| 想做什么 | 使用的命令 |
| --- | --- |
| 创建服务，选择 HTTP、gRPC、MQ 等组件 | `goairix new` |
| 给已生成并修改过的服务追加组件 | `goairix add` |
| 添加业务模块，生成接口层、应用层、领域层代码和 Wire provider | `goairix module add` |
| 组织多个服务，接入或启动网关和 etcd，管理部署 | `goairix stack` |
| 开发中按需构建并重载一个业务服务或托管网关 | `goairix stack dev <alias>` |
| 查看 stack 中服务或托管网关的容器日志 | `goairix stack logs <target>` |
| 拉取、对比或发布 etcd 中的服务与网关配置 | `goairix stack config get\|diff\|publish` |
| 给已有项目安装供 AI agent 使用的 [CLI 技能](skills/goairix-cli/SKILL.md) | `goairix skill install` |

## 单体服务

![greeter 的 HTTP 和可选 gRPC 入口共用一个用例。图中标出了进程边界、网关、仓储与消息中间件、etcd 配置与注册发现，以及日志与 OTLP 导出的路径。](docs/assets/monolith.svg)

快速开始只需选择 `http`。直接请求 `GET /v1/hello` 时，Gin 处理器把姓名交给 `SayHello`，领域服务通过 Wire 注入的内存仓储读取模板。启用 `grpc-server` 后，gRPC 入口也调用同一用例。外接网关、etcd、数据库或 Collector 时，业务代码仍运行在一个 greeter 进程里。[快速开始](#快速开始)

## 微服务

![网关转发 HTTP，order 通过 gRPC 调用 user，再发布 RabbitMQ 事件。图中展示了各服务在 etcd 注册和发现实例、读取配置，以及通过 trace_id 和 OTLP 关联跨服务遥测的路径。](docs/assets/microservices.svg)

图中以一次请求为例。order 通过 gRPC 轮询选中 user-a，随后把事件发布到 RabbitMQ。两个 user 实例共享订阅，这次由 user-b 消费。HTTP 响应中的 `served_by` 记录处理 RPC 的实例，用 `trace_id` 可以找到对应的 RPC 和消费日志。[example-order](https://github.com/goairix/example-order) · [example-user](https://github.com/goairix/example-user)

每个业务服务都保留自己的 DDD 分层，可以独立构建。用 `goairix stack` 部署时，在清单中登记服务，再通过 Docker Compose 启动。网关和 etcd 可以由 Stack 托管或接入已有实例，RabbitMQ 的连接由服务配置指定。[Stack 部署指南](docs/user-guide.md#初始化-stack-和托管后端)

## 安装

在 macOS、Linux 或 Windows x64 上准备 Git（Windows 使用 Git for Windows），并将 Go 命令安装目录（`GOBIN` 或 `GOPATH/bin`）加入 `PATH`。源码安装和服务模板所需的最低 Go 版本是 1.26.11。终端默认使用旧版本时，可以只为安装命令指定 `GOTOOLCHAIN=go1.26.11`。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix help
```

要安装指定版本，例如 `v0.10.0`，在该版本发布后将上面的 `@latest` 换成 `@v0.10.0`。Windows x64 也可以从同一版本的发布页下载可执行文件并校验。[GitHub Releases](https://github.com/goairix/cli/releases) · [PowerShell 安装和启动步骤](docs/user-guide.md#在-windows-powershell-中运行)

在 stack 中创建服务时，可以选择本机 Go 1.26.11 或更高版本，也可以让 CLI 将工具链下载到当前 stack 的 `.go/`。[工具链选择与代理](docs/user-guide.md#选择-stack-的-go-工具链)

默认使用英文提示。运行 `goairix --lang=zh new greeter` 可用中文向导选择组件，`goairix --lang=zh stack init shop` 可用中文配置部署环境，也可通过环境变量 `GOAIRIX_LANG=zh` 设为默认中文。`version`、`stack plan` 与 `stack status` 支持 `--json` 输出。

## 快速开始

创建服务时，省略 `--components` 会使用 `base`，包含 HTTP 和健康检查；传入 `--components full` 会一次启用全部组件（与 `goairix/app` 的基础设施和协议布局一致）。这个示例使用内存仓储，可直接用 Go 启动。

```sh
goairix new greeter --go-module example.com/team/greeter
cd greeter
GOWORK=off go run .
```

在另一个终端请求 Hello 接口，响应中的 `trace_id` 可以用来查找本次请求的日志。

```sh
curl -sS 'http://127.0.0.1:8080/v1/hello?name=Goairix'
```

```json
{"code":200,"data":{"greeting":"Hello, Goairix!"},"message":"success","trace_id":"0123456789abcdef0123456789abcdef"}
```

## 文档与示例

- [zsh、Bash 和 PowerShell 命令补全](docs/user-guide.md#命令补全) · 启用 Tab 补全，列出子命令、组件和 stack 服务。
- [CLI 使用手册](docs/user-guide.md) · 组件选择、已有项目扩展、DDD 模块、网关与 etcd 接入、Compose 部署和故障排查。
- [example-order](https://github.com/goairix/example-order) · 从 HTTP 接收请求，通过 gRPC 调用下游服务。
- [example-user](https://github.com/goairix/example-user) · 提供 gRPC 服务，演示实例注册和健康检查。

## 参与贡献

欢迎提交 Issue 和 Pull Request。报告问题时请附上 `goairix version`、操作系统、复现命令和错误输出。涉及 stack 时请一并提供 Docker Compose 版本。[提交 Issue](https://github.com/goairix/cli/issues)

## 许可证

本项目采用 [MIT 许可证](LICENSE)。
