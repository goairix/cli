---
name: goairix-cli
description: 使用 goairix CLI 创建和扩展 Go 服务、添加 DDD 业务模块，以及在 Docker Compose stack 中登记、部署和按需重载服务。适用于带有 .goairix.yaml 或 goairix.stack.yaml 的项目，以及首次创建这两类项目时。
---

# 使用 Goairix CLI

先确定操作对象。服务根目录有 `.goairix.yaml`，stack 根目录有 `goairix.stack.yaml`。位于 stack 子目录的服务仍是独立仓库。修改业务模块或组件时在服务目录运行，调整部署绑定时回到 stack 目录。用 `goairix version` 查看本机 CLI 和模板版本，用 `goairix <子命令> --help` 核对参数。需要中文提示时加 `--lang=zh`。

## 创建或扩展服务

- 创建独立服务时，从父目录运行 `goairix new greeter --go-module example.com/team/greeter --components http`，把示例 module 换成调用方指定的路径。自动化调用传全参数，组件用逗号分隔。目标目录须尚未存在。
- 追加组件时，在服务根目录运行 `goairix add health redis --dry-run` 查看变更，再去掉 `--dry-run` 执行。这里组件名用空格分隔。CLI 按项目记录的模板版本与 SHA-256 合并代码。遇到冲突时检查报告中的本地改动，保留 `.goairix.yaml` 的模板锁。
- 添加业务模块时，运行 `goairix module add user --dry-run`，确认后执行 `goairix module add user`。生成内容包括 DDD 各层和模块的 Wire provider。按业务需要接入模块集合、注册路由或 RPC 方法，再运行 `make wire` 和 `make test`。生成项目的 `make test` 会关闭 Go workspace，选择了 `grpc-server` 时会分别测试 `api/` 契约模块和服务主模块。
- `new`、`add` 和 `module add` 均支持 `--dry-run`。服务的 HTTP 监听与接入网关有各自的开关。服务间 gRPC 直连，选择 `registry` 时同时选择 `grpc-server` 或 `grpc-client`。

## 管理开发 stack

从父目录运行 `goairix stack init shop`，然后进入 `shop/`。在交互向导中选择接入已有网关和 etcd，或交给 stack 托管。非交互调用生成最小清单。要运行下面的配置发布示例，先在向导或 `goairix.stack.yaml` 中配置 `configCenter.backend` 和 `configCenter.keyPrefix`。

| 在 stack 根目录要做的事 | 命令 |
| --- | --- |
| 复用本机已检出的外部服务 | `goairix stack service add ../greeter --as greeter --dry-run` |
| 在 stack 中创建供团队检出的服务 | `goairix stack service new catalog --go-module example.com/team/catalog --components http,grpc-server,config-center --repo https://github.com/YOUR-ORG/catalog.git --branch main --dry-run` |
| 查看清单、源码位置和绑定 | `goairix stack plan` |
| 部署、查看状态、停止 | `goairix stack up`、`goairix stack status`、`goairix stack down` |

`service add` 和 `service new` 会根据现有 stack 与服务组件推导配置 key、HTTP 路由和 gRPC 注册绑定。核对预览后去掉 `--dry-run`。上例中的 `../greeter` 由每位开发者自行检出，CLI 只会自动克隆 stack 目录内缺失的服务。

团队共享 `catalog` 时，将示例仓库地址、Go 模块名和分支替换为实际值。新服务生成在 `shop/catalog/`，把服务代码提交并推送到指定分支，把 stack 清单提交到部署仓库。其他开发者检出部署仓库后，`goairix stack up` 会把缺失的服务克隆到 `catalog/`。如果团队已有服务仓库，先将其检出到 stack 下的 `./catalog`，再用 `goairix stack service add ./catalog --repo https://github.com/YOUR-ORG/catalog.git --branch main` 登记。

非交互运行 `stack service new` 时，CLI 在 stack 根目录的 `.go/` 安装并复用所需的最低 Go 版本。交互运行时可以选择已有的同版本或更高版本 SDK。网络需要代理时，把 `HTTPS_PROXY` 传给本次命令。

首次分配托管 etcd 数据卷时使用 `goairix stack up --bootstrap`，后续启动使用 `stack up`。

在已部署的 stack 中，按变更范围执行相应命令。

- 修改 Go 代码或静态模式下的本地配置后，完成一批编辑再运行一次 `goairix stack dev catalog`。修改托管网关源码或本地网关配置时使用 `goairix stack dev gateway`。etcd 模式下在 `gateway.configFrom.key` 对应的完整文档中维护网关路由与静态上游。
- 修改 etcd 中的业务配置时，先用 `goairix stack plan` 核对 `catalog` 的配置 key，例如前缀为 `/shop/config/` 时应显示 `/shop/config/catalog`。将要发布的完整业务配置写入 `local/catalog.yaml`，然后执行 `goairix stack config publish catalog --file local/catalog.yaml`。
- 启动报配置不完整时，用 `goairix stack status` 查托管 etcd 管理地址和目标来源。运行 `goairix stack config render catalog --out local/catalog.base.yaml` 导出本地装配结果，将远端已有修改合入后再发布，最后运行 `goairix stack up`。输出路径的父目录须存在，文件须是新文件。
- 网关的 `gateway.configFrom` 始终指向完整配置。托管网关可以 `render gateway`，绑定 etcd 时可用 `goairix stack config publish gateway --file local/gateway.yaml`。外部网关由其维护方发布，stack 只读校验。
- 修改 stack 清单、服务标识或部署拓扑后，先查看 `goairix stack plan`，再用 `goairix stack up` 应用。重载失败时用 `goairix stack status` 查看待恢复的服务。

已有目录可运行 `goairix skill install` 单独安装本技能。CLI 的完整选项和配置示例见[使用手册](https://github.com/goairix/cli/blob/main/docs/user-guide.md)。
