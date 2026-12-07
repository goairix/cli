---
name: goairix-cli
description: 使用 goairix CLI 创建和扩展 Go 服务、添加 DDD 业务模块，以及在 Docker Compose stack 中登记、部署和按需重载服务。适用于带有 .goairix.yaml 或 goairix.stack.yaml 的项目，以及首次创建这两类项目时。
---

# 使用 Goairix CLI

先确定操作对象。服务根目录有 `.goairix.yaml`，stack 根目录有 `goairix.stack.yaml`。位于 stack 子目录的服务仍是独立仓库。修改业务模块或组件时在服务目录运行，调整部署绑定时回到 stack 目录。用 `goairix version` 查看本机 CLI 和模板版本，用 `goairix <子命令> --help` 核对参数。需要中文提示时加 `--lang=zh`。

## 创建或扩展服务

- 创建独立服务时，从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`，把示例 module 换成调用方指定的路径。自动化调用传全参数，组件用逗号分隔。目标目录须尚未存在。
- 追加组件时，在服务根目录运行 `goairix add health redis --dry-run` 查看变更，再去掉 `--dry-run` 执行。这里组件名用空格分隔。CLI 按项目记录的模板版本与 SHA-256 合并代码。遇到冲突时检查报告中的本地改动，保留 `.goairix.yaml` 的模板锁。
- 添加业务模块时，运行 `goairix module add user --dry-run`，确认后执行 `goairix module add user`。生成内容包括 DDD 各层和模块的 Wire provider。按业务需要接入模块集合、注册路由或 RPC 方法，再运行 `make wire` 和 `GOWORK=off go test ./...`。
- `new`、`add` 和 `module add` 均支持 `--dry-run`。服务的 HTTP 监听与接入网关有各自的开关。服务间 gRPC 直连，选择 `registry` 时同时选择 `grpc-server` 或 `grpc-client`。

## 管理开发 stack

从父目录运行 `goairix stack init shop`，然后进入 `shop/`。在交互向导中选择接入已有网关和 etcd，或交给 stack 托管。非交互调用生成最小清单。

| 在 stack 根目录要做的事 | 命令 |
| --- | --- |
| 登记已经存在的服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在 stack 中创建并登记独立服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http --dry-run` |
| 查看清单、源码位置和绑定 | `goairix stack plan` |
| 部署、查看状态、停止 | `goairix stack up`、`goairix stack status`、`goairix stack down` |

`service add` 和 `service new` 会根据现有 stack 与服务组件推导配置 key、HTTP 路由和 gRPC 注册绑定。核对预览后去掉 `--dry-run`。新服务默认创建在 stack 根目录下。如果需要在其他开发机克隆缺失的 checkout 时，登记时同时传入 `--repo` 和 `--branch`。首次分配托管 etcd 数据卷时使用 `goairix stack up --bootstrap`，后续启动使用 `stack up`。

在已部署的 stack 中，按变更范围执行相应命令。

- 修改 Go 代码或本地配置后，完成一批编辑再运行一次 `goairix stack dev catalog`。修改托管网关源码或文件路由时使用 `goairix stack dev gateway`。
- 修改服务绑定到 etcd 的业务配置时，用 `goairix stack config publish catalog --file local/catalog.yaml` 发布到该服务的配置 key。
- 修改 stack 清单、服务标识或部署拓扑后，先查看 `goairix stack plan`，再用 `goairix stack up` 应用。重载失败时用 `goairix stack status` 查看待恢复的服务。

已有目录可运行 `goairix skill install` 单独安装本技能。CLI 的完整选项和配置示例见[使用手册](https://github.com/goairix/cli/blob/main/docs/user-guide.md)。
