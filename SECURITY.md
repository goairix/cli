# Security Policy

## 支持的版本

我们为最新发布的次版本（Minor）提供安全修复。建议始终升级至最新的正式版本。

| 版本 | 是否提供安全更新 |
| --- | --- |
| 最新稳定版（Current） | 是 |
| 更早的历史版本 | 否（请升级至最新版本） |

## 报告安全漏洞

如果您发现 `goairix` CLI 或其内置模板、下载校验链路中的安全问题，**请勿通过公开 Issue 披露**，请通过以下私密渠道报告：

- **GitHub Security Advisories**：访问 [Report a vulnerability](https://github.com/goairix/cli/security/advisories/new) 提交私密漏洞报告。

报告时请尽量包含：
- 受影响的 `goairix version` 输出与操作系统/架构；
- 最小可复现步骤或概念验证（PoC）；
- 潜在影响范围评估。

我们将在收到报告后尽快确认响应，并在修复发布后同步公开安全公告。

## 验证官方发布产物

官方仅通过 `go install github.com/goairix/cli/cmd/goairix@<version>` 与 [GitHub Releases](https://github.com/goairix/cli/releases) 分发预编译二进制与模板包。

### 1. 校验 SHA-256 摘要
从对应 Release 下载二进制与 `SHA256SUMS`：

```sh
sha256sum -c --ignore-missing SHA256SUMS
# macOS 可使用：
shasum -a 256 -c --ignore-missing SHA256SUMS
```

### 2. 验证 GitHub 构建溯源证明（Build Provenance Attestation）
每次正式 Release 均通过 GitHub Actions OIDC 为所有二进制与 `goairix-templates.zip` 签发 SLSA 构建溯源证明，可使用 [GitHub CLI](https://cli.github.com/) 验证：

```sh
gh attestation verify goairix-<os>-<arch> --repo goairix/cli
gh attestation verify goairix-templates.zip --repo goairix/cli
```

## 内置安全边界说明

- **模板包完整性校验**：历史模板包下载强制校验 `.goairix.yaml` 中记录的 `sha256` 摘要，默认限制重定向主机为官方 GitHub 域名；私有镜像需显式设置 `GOAIRIX_TEMPLATE_BASE_URL`。
- **本地开发默认绑定**：`goairix stack` 启动的托管网关、业务服务与本地中间件默认仅绑定 `127.0.0.1` 回环地址，不向局域网/公网暴露端口。
- **本地中间件默认凭证**：`stack` 为本地开发容器（PostgreSQL / MySQL / RabbitMQ / MinIO）生成的默认账号密码仅用于本机开发联调，**切勿直接用于生产或公网环境**。
- **运行时状态文件**：工作区运行时状态（`.goairix/` 与 `pids.json`）默认采用 `0700`/`0600` 权限创建。
