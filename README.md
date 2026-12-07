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
| 给已有项目安装供 AI agent 使用的 [CLI 技能](skills/goairix-cli/SKILL.md) | `goairix skill install` |

## 单体服务

![greeter 单进程调用链，从 HTTP 处理器经应用层进入领域层，再通过内存仓储读取问候模板。](docs/assets/monolith.svg)

用 `goairix new` 只选择 `http` 组件即可运行这个示例。启动时，Wire 生成的装配代码把内存仓储注入领域服务。一次请求在同一进程内完成，返回问候语和 `trace_id`。[快速开始](#快速开始)

## 微服务

![Hello 微服务调用链，网关转发给 order，order 通过 gRPC 直连 user，再向 RabbitMQ 发布事件，由一个 user 实例消费。etcd 提供实例地址。](docs/assets/microservices.svg)

图中以一次请求为例。order 通过 gRPC 轮询选中 user-a，随后把事件发布到 RabbitMQ。两个 user 实例共享订阅，这次由 user-b 消费。HTTP 响应中的 `served_by` 记录处理 RPC 的实例，用 `trace_id` 可以找到对应的 RPC 和消费日志。[example-order](https://github.com/goairix/example-order) · [example-user](https://github.com/goairix/example-user)

每个业务服务都保留自己的 DDD 分层，可以独立构建。用 `goairix stack` 部署时，在清单中登记服务，再通过 Docker Compose 启动。网关和 etcd 可以由 Stack 托管或接入已有实例，RabbitMQ 的连接由服务配置指定。[Stack 部署指南](docs/user-guide.md#初始化-stack-和托管后端)

## 安装

在 macOS 或 Linux 上准备 Git，并将 Go 命令安装目录（`GOBIN` 或 `GOPATH/bin`）加入 `PATH`。源码安装和服务模板所需的最低 Go 版本是 1.26.11。终端默认使用旧版本时，可以只为安装命令指定 `GOTOOLCHAIN=go1.26.11`。

```sh
go install github.com/goairix/cli/cmd/goairix@latest
goairix help
```

在 stack 中创建服务时，可以选择本机 Go 1.26.11 或更高版本，也可以让 CLI 将工具链下载到当前 stack 的 `.go/`。[工具链选择与代理](docs/user-guide.md#选择-stack-的-go-工具链)

默认使用英文提示。运行 `goairix --lang=zh new greeter` 可用中文向导选择组件，`goairix --lang=zh stack init shop` 可用中文配置部署环境。

## 快速开始

创建一个 HTTP 服务，直接用 Go 启动。这个示例使用内存仓储。

```sh
goairix new greeter --go-module example.com/team/greeter --components http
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

- [zsh 和 Bash 命令补全](docs/user-guide.md#命令补全) · 启用 Tab 补全，列出子命令、组件和 stack 服务。
- [CLI 使用手册](docs/user-guide.md) · 组件选择、已有项目扩展、DDD 模块、网关与 etcd 接入、Compose 部署和故障排查。
- [example-order](https://github.com/goairix/example-order) · 从 HTTP 接收请求，通过 gRPC 调用下游服务。
- [example-user](https://github.com/goairix/example-user) · 提供 gRPC 服务，演示实例注册和健康检查。

## 参与贡献

欢迎提交 Issue 和 Pull Request。报告问题时请附上 `goairix version`、操作系统、复现命令和错误输出。涉及 stack 时请一并提供 Docker Compose 版本。[提交 Issue](https://github.com/goairix/cli/issues)

## 许可证

本项目采用 [MIT 许可证](LICENSE)。
