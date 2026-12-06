# Stack 集成测试

在 CLI 仓库根目录运行。普通与竞态测试使用临时工作区。容器用例显式设置 `GOAIRIX_STACK_E2E=1`，需要可用的 Docker daemon、现代 `docker compose` 插件、Go 1.26.11、Git，以及构建锁定镜像与 Go 模块的网络或缓存。

```sh
GOWORK=off go test -count=1 -timeout=60m ./...
GOWORK=off go test -race -count=1 -timeout=90m ./...
GOAIRIX_STACK_E2E=1 GOWORK=off go test -v -count=1 -timeout=120m ./tests/stack
```

HTTP 用例从新建服务实际构建镜像，发送 Hello 请求并核对重复部署时的容器 ID。etcd 用例分别建立单成员、三成员和启用私有 CA 与账号权限的独立集群。网关用例读取实际路由文档、验证剥离前缀后的 HTTP 响应和实例租约。公开示例另需临时 RabbitMQ，并精确检出对应的 Git 提交。

测试使用独立项目名和临时目录，仅清理夹具创建并识别的容器、网络、卷和镜像。公共基础镜像与 Docker 构建缓存可供后续测试复用。不要对共享开发机执行全局 Docker 清理。
