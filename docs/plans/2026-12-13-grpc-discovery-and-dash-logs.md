# Goairix gRPC 零配置服务发现与 `stack dash` 日志体验升级方案

- 日期：2026-12-13
- 涉及仓库：
  1. `github.com/goairix/rpc`（`/Users/dysodeng/project/go/cloud/microservices/rpc`）
  2. `github.com/goairix/app`（`/Users/dysodeng/project/go/cloud/microservices/app`）
  3. `github.com/goairix/cli`（`/Users/dysodeng/project/go/cloud/microservices/cli`）

---

## 优先级 1：gRPC 客户端“注册中心零配置发现 + 静态配置按需覆盖”

### 1.1 问题背景与根因

当前当工作区已启用 etcd 服务注册中心（`infra.etcd.enabled: true`）时，调用方（例如 `chat` 调用 `passport.AccountService`）仍存在三处不合理的强耦合：

1. **`rpc` 层缺少连接池/缓存职责**：`rpc.ServiceDiscovery.ServiceConn(serviceName, opts...)` 每次调用都会新建一个 `*grpc.ClientConn`，调用方若想按需懒发现，必须自己在业务侧重复实现并发安全的连接缓存、去重与关闭逻辑。
2. **`app` 模板与 `cli` 脚手架启动期强校验**：
   - `di.InitApp(ctx)` 默认 `targets = nil`，导致 `provideGRPCClients` 直接返回 `nil`；开发者不得不手动修改 `cmd/app/app.go` 改为 `di.InitAppWithTargets(ctx, []string{"passport"})`。
   - `provider.GRPCClients.Conn(name)` 只查找启动期预建好的 `map`，无法在首次调用时通过注册中心动态发现。
   - `config.ValidateGRPCTarget(name)` 强制要求每个下游都必须显式写在 `grpc_client.targets` 里，不写直接阻断进程启动。
3. **`cli` 工作区清单冗余要求 `grpcClients`**：即使已开启 etcd 注册中心，`stack link` / 交互向导仍诱导或要求往 `goairix.stack.yaml` 填写 `grpcClients`，失去了服务注册中心的意义。

### 1.2 架构设计原则

- **连接缓存归 `rpc`**：连接复用、并发去重（单飞/锁保护）与统一优雅关闭属于 RPC 客户端基础设施，应由 `github.com/goairix/rpc` 承担。
- **注册中心零配置、静态模式可覆盖**：
  - 有 etcd 服务发现时，业务侧直接按服务注册名按需获取连接，**零配置启动、不阻塞启动、对端未就绪不影响本服务启动**。
  - 无 etcd（纯静态开发）或需要覆写特定下游地址/别名时，继续通过 `grpc_client.targets` / `goairix.stack.yaml` 的 `grpcClients` 显式覆盖。
- **100% 向后兼容**：保留 `rpc.ServiceDiscovery` 原接口、`di.InitAppWithTargets`、`provider.GRPCClients.Conn(name)` 与 `grpcClients` 清单字段。

### 1.3 分层改造方案

#### Layer 1：`github.com/goairix/rpc`（连接缓存池）

在 `rpc` 根包新增 `client_pool.go`（与 `client_pool_test.go`）：

```go
// ClientPool 线程安全地按 serviceName 缓存并复用基于 ServiceDiscovery 创建的 *grpc.ClientConn，
// 并在 Close 时统一释放所有已创建的连接。
type ClientPool interface {
    // Get 按服务名获取（或懒创建并缓存）*grpc.ClientConn；相同 serviceName 复用同一连接。
    Get(serviceName string, opts ...ServiceDiscoveryOption) (*grpc.ClientConn, error)
    // Remove 移除并关闭指定服务的缓存连接（可选，便于主动刷新）。
    Remove(serviceName string) error
    // Close 关闭池中所有缓存连接，幂等且之后再调用 Get 返回 ErrClientPoolClosed。
    Close() error
}

func NewClientPool(discovery ServiceDiscovery, defaultOpts ...ServiceDiscoveryOption) ClientPool
```

关键语义：
- 并发安全（`sync.RWMutex` + double-check；关闭状态原子/锁保护），多线程并发首次 `Get("passport.AccountService")` 只创建一个 `*grpc.ClientConn`。
- 支持传入池级默认 `ServiceDiscoveryOption`（如默认 LB、OTel tracing、keepalive、retry/breaker），单次 `Get` 可追加覆盖选项。
- 校验 `serviceName` 非空且不含空白，避免非法 target 进入缓存。
- `Close()` 幂等，汇总关闭所有缓存连接的错误并返回 `errors.Join(...)`。

#### Layer 2：`github.com/goairix/app` 与 `cli` 服务模板

改造 `internal/di/provider/grpc_clients.go`、`internal/di/resources.go` 及 `cli/internal/scaffold/templates/` 对应模板：

1. **升级 `provider.GRPCClients`**：
   - 持有 `cfg *config.Config`、`mu sync.Mutex`、静态连接表 `fixed map[string]*grpc.ClientConn`、懒初始化的 `discoveryPool rpc.ClientPool` 与 `backend io.Closer`。
   - **新增 `Dial(name string) (*grpc.ClientConn, error)`**：
     1. 若 `cfg.GRPCClient.Targets[name]` 存在：
        - `mode == "fixed"`：按 `address` 建连并缓存到 `fixed[name]`；
        - `mode == "discovery"`：校验 `etcd.grpc.addr` 非空，通过 `discoveryPool.Get(target.ServiceName)` 获取并复用缓存连接。
     2. 若 `cfg.GRPCClient.Targets[name]` **不存在**，但 `etcd.grpc.addr != ""`：
        - **注册中心零配置回退**：直接把 `name` 当作注册中心服务名（如 `"passport.AccountService"`），通过 `discoveryPool.Get(name)` 懒建连并缓存！
     3. 否则返回清晰错误：`grpc target %q is not configured and etcd.grpc.addr is empty`。
   - **升级 `Conn(name string) *grpc.ClientConn`**（保持签名 100% 兼容）：
     - 先返回已缓存的连接；若未命中但可懒解析（显式 target 或已配 `etcd.grpc.addr`），内部调用 `Dial(name)` 自动建连（失败返回 `nil`）。
   - **保留 `NewGRPCClients(cfg, names)`**：对显式传入的 `names` 仍执行启动期预校验与预建连（兼容 `InitAppWithTargets`）；当 `names` 为空时，只要 `etcd.grpc.addr != ""` 或 `len(cfg.GRPCClient.Targets) > 0` 即返回可用句柄（不返回 `nil`，且不强制提前连接 etcd）。
   - **`Close()`**：统一关闭 `fixed` 中全部静态连接、`discoveryPool.Close()` 与 `backend.Close()`。

2. **升级 `internal/di/resources.go` (`provideGRPCClients`)**：
   - 不再在 `len(req.targets) == 0` 时直接返回 `nil`；只要 `len(req.targets) > 0 || cfg.HasGRPCDiscovery() || len(cfg.GRPCClient.Targets) > 0`，即构建并返回 `*provider.GRPCClients` 托管给 `owner.own(clients.Close)`。
   - 开发者在 `cmd/app/app.go` 保持默认的 `di.InitApp(runCtx, configPath...)` 即可直接注入 `*provider.GRPCClients` 并调用 `clients.Dial("passport.AccountService")`，无需再改 `cmd/app/app.go`。

#### Layer 3：`github.com/goairix/cli` 工作区与命令

1. **`internal/stack/bindings.go`**：
   - 将注入 `etcd.grpc.addr` / `etcd.grpc.key_prefix` 的条件从 `s.HasComponent("registry")` 扩展为 `s.HasComponent("registry") || s.HasComponent("grpc-client")`，确保仅引入 `grpc-client` 的纯调用方也能拿到工作区 etcd 地址。
2. **`internal/stack/link.go`**：
   - `goairix stack link <caller> <peer>`：当 `m.EtcdEnabled()` 为 true（已开启注册中心）时，默认**只写本地 `go.mod` `replace`**，不再往 `goairix.stack.yaml` 写 `grpcClients`（同时打印提示：已开启 etcd 注册中心，业务代码可直接 `clients.Dial("<peer>.<Service>")` 零配置发现；若需强制静态直连可传 `--static`）。
   - 纯静态模式（未开启 etcd）或传入 `--static` 时，才自动往 `goairix.stack.yaml` 写入 `grpcClients.<peer>: { target: <peer> }`。
3. **`internal/cli/stack_attach.go` & `proto new`**：
   - 交互式 `stack service new/add` 在 `m.EtcdEnabled()` 时跳过/弱化 `grpcClients` 必填提问，提示可直接走注册中心发现。
   - `goairix proto new <name>` 提示改为优先推荐注册中心服务名 `clients.Dial("<app>.<Title>Service")`，并说明纯静态模式才需要配 `grpcClients`。
4. **`internal/stack/routes.go`**：
   - `stack routes` 的 gRPC 调用拓扑同时汇总显式 `grpcClients`（静态/覆写）与 `ListLocalLinks` 检测到的跨服务本地 `api` 引用（标记为 `discovery`）。

---

## 优先级 2：`stack dash` 日志体验升级

针对 [internal/stack/dash.go](file:///Users/dysodeng/project/go/cloud/microservices/cli/internal/stack/dash.go) 解决单行截断与大日志浏览问题：

1. **自动软折行（`w` 键切换，默认开启）**：
   - 新增 `wrapLines bool`（默认 `true`），按右侧栏实际字符显示宽度（兼容 CJK 2 列宽）将长日志拆分为多条可视行，续行统一缩进对齐，高亮搜索词与 `ERROR`/`WARN` 颜色在折行后保持正确。
   - 关闭折行（`[NOWRAP]`）时支持 **`<` / `>`（及 `,` / `.`）左右水平滚动**（步长 16 列），状态栏显示偏移 `+N`。
2. **一键用系统 Pager 打开完整原始日志文件（`v` 键）**：
   - 临时退出 Alternate Screen 并恢复终端规范模式，调用 `$PAGER`（默认 `less -R +G`）打开当前选中服务的 `.goairix/logs/<alias>.log`，退出 Pager 后自动恢复 raw mode 与 Alternate Screen 回到 `dash`。
3. **调大日志内存缓冲与完整定位键**：
   - `maxLogLinesPerTarget` 由 `2000` 提升至 **`5000`**。
   - 支持 `g` / `Home` 跳至顶部、`G` / `End` 跳回最新并恢复 `[FOLLOW]`、`PgUp`/`PgDn`（`[`/`]`）翻页。
4. **顶部日志状态栏完善**：
   - 展示当前服务、命中/总行数、`[FOLLOW]`/`[PAUSED]`、`[WRAP]`/`[NOWRAP +N]`、`[ERR/WARN]`、`/search`，并在 `?` 帮助浮层补充 `w` / `<` / `>` / `v` / `g` 说明。

---

## 实施与发版顺序

1. **`rpc`**：同步 `rpc-work/rpc` 至 `ff448d4`，切分支实现 `ClientPool` + 全量单测（含 `-race` 并发测试），准备提交与发布 `v0.3.5`（或由本地验证后统一推 tag）。
2. **`app` + `cli` 模板**：升级 `provider.GRPCClients`（基于 `rpc.ClientPool`）与 `provideGRPCClients`（在 `rpc` 新版未推远端前通过本地验证并在 `rpc` 发版后锁版本），同步到 `cli/internal/scaffold/templates/`。
3. **`cli` 工作区与 `dash`**：完成 `bindings.go` / `link.go` / `routes.go` / `proto new` 更新 + `dash.go` 长行折行/水平滚动/`less` 完整日志查看。
4. **`agent/` 真实联调验证**：删掉 `agent/goairix.stack.yaml` 中 `chat.grpcClients`、恢复 `chat/cmd/app/app.go` 为默认 `di.InitApp`，仅靠 `clients.Dial("passport.AccountService")` 完成 `Gateway -> chat -> etcd 发现 -> passport` 零配置全链路验证！
