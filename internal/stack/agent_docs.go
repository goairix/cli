package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// WorkspaceAgentDocFile is the workspace-level AI Agent guide in the stack root.
	WorkspaceAgentDocFile  = "AGENTS.md"
	workspaceGeminiDocFile = "GEMINI.md"
	workspaceClaudeDocFile = "CLAUDE.md"
	workspaceAgentRef      = "@./AGENTS.md\n"

	agentTopologyStart = "<!-- goairix:topology:start -->"
	agentTopologyEnd   = "<!-- goairix:topology:end -->"
)

type agentServiceRow struct {
	Alias      string
	Name       string
	RelPath    string
	Module     string
	Components []string
	Route      string
	Strip      bool
	ConfigMode string
}

type agentGRPCEdge struct {
	From     string
	To       string
	Mode     string
	Note     string
	Key      string
	PeerName string
}

// writeInitialAgentDocs creates AGENTS.md, GEMINI.md, and CLAUDE.md inside a newly staged stack directory.
func writeInitialAgentDocs(stage *os.Root, m Manifest) error {
	doc := renderWorkspaceAgentDoc(m, nil, nil)
	if err := replaceFile(stage, WorkspaceAgentDocFile, nil, []byte(doc), 0644); err != nil {
		return err
	}
	if err := replaceFile(stage, workspaceGeminiDocFile, nil, []byte(workspaceAgentRef), 0644); err != nil {
		return err
	}
	return replaceFile(stage, workspaceClaudeDocFile, nil, []byte(workspaceAgentRef), 0644)
}

// SyncWorkspaceAgentDocs refreshes the managed topology section inside the workspace
// root AGENTS.md (creating AGENTS.md / GEMINI.md / CLAUDE.md if absent) while preserving
// any user-written content outside the managed markers.
func SyncWorkspaceAgentDocs(root string) error {
	real, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(real)
	if err != nil {
		return err
	}
	rows, edges := collectWorkspaceTopology(real, m)
	section := renderTopologyBlock(m, rows, edges)

	agentsPath := filepath.Join(real, WorkspaceAgentDocFile)
	existing, readErr := os.ReadFile(agentsPath)
	var updated string
	switch {
	case readErr == nil:
		updated = spliceTopologySection(string(existing), section)
	case os.IsNotExist(readErr):
		updated = renderWorkspaceAgentDoc(m, rows, edges)
	default:
		return readErr
	}
	if err := os.WriteFile(agentsPath, []byte(updated), 0644); err != nil {
		return err
	}
	for _, refFile := range []string{workspaceGeminiDocFile, workspaceClaudeDocFile} {
		p := filepath.Join(real, refFile)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := os.WriteFile(p, []byte(workspaceAgentRef), 0644); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectWorkspaceTopology(root string, m Manifest) ([]agentServiceRow, []agentGRPCEdge) {
	aliases := keys(m.Services)
	rows := make([]agentServiceRow, 0, len(aliases))
	nameByAlias := make(map[string]string, len(aliases))
	apiModToAlias := make(map[string]string, len(aliases))

	for _, alias := range aliases {
		binding := m.Services[alias]
		rel := filepath.ToSlash(filepath.Clean(binding.Path))
		row := agentServiceRow{
			Alias:      alias,
			Name:       alias,
			RelPath:    rel,
			ConfigMode: binding.EffectiveConfigMode(),
		}
		if binding.Route != nil && binding.Route.Prefix != "" {
			row.Route = binding.Route.Prefix
			row.Strip = binding.Route.StripPrefix
		}
		if sp, err := previewService(root, alias, binding, m); err == nil {
			if sp.Name != "" {
				row.Name = sp.Name
			}
			row.Module = sp.Module
			row.Components = slices.Clone(sp.Components)
			if sp.Module != "" {
				apiModToAlias[strings.TrimSuffix(sp.Module, "/")+"/api"] = alias
			}
		}
		nameByAlias[alias] = row.Name
		rows = append(rows, row)
	}

	var edges []agentGRPCEdge
	seenEdge := map[string]bool{}

	for _, alias := range aliases {
		binding := m.Services[alias]
		for _, k := range keys(binding.GRPCClients) {
			gt := binding.GRPCClients[k]
			to := gt.Target
			mode := "static (grpcClients)"
			note := fmt.Sprintf("`grpcClients.%s`", k)
			if to == "" && gt.ServiceName != "" {
				to = gt.ServiceName
				mode = "discovery (etcd)"
				note = fmt.Sprintf("`clients.Dial(%q)`", k)
			} else if to == "" && gt.Address != "" {
				to = gt.Address
				mode = "fixed"
				note = fmt.Sprintf("`%s`", gt.Address)
			}
			if to == "" {
				continue
			}
			edgeKey := alias + "->" + to
			seenEdge[edgeKey] = true
			edges = append(edges, agentGRPCEdge{
				From:     alias,
				To:       to,
				Mode:     mode,
				Note:     note,
				Key:      k,
				PeerName: nameByAlias[to],
			})
		}
	}

	if links, err := ListLocalLinks(root); err == nil {
		for _, l := range links {
			peerAlias, ok := apiModToAlias[l.Module]
			if !ok || peerAlias == l.Caller {
				continue
			}
			edgeKey := l.Caller + "->" + peerAlias
			if seenEdge[edgeKey] {
				continue
			}
			seenEdge[edgeKey] = true
			peerName := nameByAlias[peerAlias]
			if peerName == "" {
				peerName = peerAlias
			}
			mode := "discovery (etcd)"
			note := fmt.Sprintf("`clients.Dial(\"%s.<Service>\")`（零配置服务发现）", peerName)
			if !m.EtcdEnabled() {
				mode = "go.work"
				note = fmt.Sprintf("工作区 `go.work` 本地解析 `%s`", l.RelPath)
			}
			edges = append(edges, agentGRPCEdge{
				From:     l.Caller,
				To:       peerAlias,
				Mode:     mode,
				Note:     note,
				Key:      "api",
				PeerName: peerName,
			})
		}
	}

	return rows, edges
}

func renderWorkspaceAgentDoc(m Manifest, rows []agentServiceRow, edges []agentGRPCEdge) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s 工作区指南\n\n", m.Name)
	sb.WriteString("本文件面向 AI Agent 与开发者，说明当前 **微服务工作区** 的整体结构、基础设施、服务拓扑与多服务联调约定。\n")
	sb.WriteString("本文件只负责工作区全局视角；进入具体业务服务目录修改代码时，请以该服务根目录内的 `AGENTS.md`（DDD 分层、代码规范、测试约定）为准。\n\n")
	sb.WriteString(renderTopologyBlock(m, rows, edges))
	sb.WriteString("\n\n## 工作区结构与协作约定\n\n")
	sb.WriteString("- 编排清单：`goairix.stack.yaml` 定义当前工作区的网关、中间件与服务绑定关系；运行时日志与 PID 状态位于 `.goairix/`（已忽略）。\n")
	sb.WriteString("- 独立仓库：每个业务服务目录都是独立 Git 仓库，提交、打标和 CI 均在对应服务目录内独立维护。\n")
	sb.WriteString("- 新增或挂载服务：统一使用 `goairix stack service new <name>` 或 `goairix stack service add <dir>`，命令会自动更新 `goairix.stack.yaml` 与上方拓扑块。\n")
	if m.EtcdEnabled() {
		sb.WriteString("- 跨服务 gRPC 调用：执行 `goairix stack link <caller> <peer>`（通过工作区根目录 `go.work` 接管本地 `api` 解析，严禁在服务 `go.mod` 写跨仓库 `replace`），业务代码直接调用 `clients.Dial(\"<peer>.<Service>\")` 通过本地 etcd 零配置发现并复用连接池。\n")
	} else {
		sb.WriteString("- 跨服务 gRPC 调用：执行 `goairix stack link <caller> <peer>` 通过工作区 `go.work` 关联本地 `api` 契约并在 `goairix.stack.yaml` 登记静态 `grpcClients` 绑定。\n")
	}
	sb.WriteString("- Proto 契约版本管理：修改某服务的 `.proto` 后先执行 `goairix stack gen <alias>`；合入主干或发版前在提供方服务执行 `goairix proto release` 打 `api/vX.Y.Z` 标签，再在工作区运行 `goairix stack proto sync` 更新调用方 `go.mod` 版本。\n")
	sb.WriteString("- 同步拓扑文档：如果手动编辑了 `goairix.stack.yaml`，执行 `goairix stack sync` 即可刷新上方自动维护的拓扑块。\n\n")
	sb.WriteString("## AI Agent 开发与联调守则\n\n")
	sb.WriteString("- **优先遵循 Goairix CLI 技能**：执行任何脚手架、联调、巡检、升级或镜像构建任务前，先读取并遵循工作区内置技能 [`.agents/skills/goairix-cli/SKILL.md`](.agents/skills/goairix-cli/SKILL.md)（及同目录 `references/` 深度参考手册；若落后可执行 `goairix skill install --update` 同步）。\n")
	sb.WriteString("- **先读快照再动手**：优先运行 `goairix context --json`（或 `goairix stack context --json`），一次获取工作区运行状态、路由、gRPC 调用边、各服务组件、Proto 契约状态与架构告警，无需多次拼凑只读命令。\n")
	sb.WriteString("- **非交互防阻塞红线**：在无 TTY 的自动化环境或 Agent 工具调用中，**禁止直接前台运行**会阻塞/占用终端的交互命令（`stack dash`、`stack web`、`stack up --watch`、`stack logs -f`、`stack shell`、`goairix dev`）；改用 `goairix context --json`、`stack status/routes/check --json`、`stack logs <target> --tail 100`、`stack open --no-browser` 与 `--dry-run`。\n")
	sb.WriteString("- **禁止手改自动生成物**：`go.work`、`.goairix/`、`internal/di/wire_gen.go`、`api/generated/` 及上方 `goairix:topology` 标记块均由工具维护，修改源码或清单后应运行对应生成/同步命令。\n")
	sb.WriteString("- **改动后验证闭环**：改 DI / Proto 后执行 `goairix stack gen <alias>`；改业务代码后执行 `goairix stack check --json` 与 `goairix stack test <alias>`；提交前确保目标服务 `goairix check --staged` 通过。\n\n")
	sb.WriteString("## 常用工作区命令\n\n")
	sb.WriteString("```bash\n")
	sb.WriteString("goairix context --json           # 一次获取工作区完整只读上下文快照（推荐 AI Agent 优先调用）\n")
	sb.WriteString("goairix stack up                 # 启动本地中间件、托管网关与全部服务\n")
	sb.WriteString("goairix stack status --json      # 查看各中间件、网关与服务运行状态\n")
	sb.WriteString("goairix stack routes --json      # 查看网关 HTTP 路由与服务间 gRPC 调用拓扑\n")
	sb.WriteString("goairix stack logs <alias> --tail 100  # 非阻塞查看最近日志\n")
	sb.WriteString("goairix stack dash               # 打开交互式全屏控制台（仅人类交互终端使用）\n")
	sb.WriteString("goairix stack web                # 启动本地 Web 管理控制台（仅人类使用，前台运行）\n")
	sb.WriteString("goairix stack restart <alias>    # 重新编译并重启单个服务或网关\n")
	sb.WriteString("goairix stack link <from> <to>   # 关联跨服务 api 契约用于本地联调\n")
	sb.WriteString("goairix stack test               # 运行工作区全部服务测试\n")
	sb.WriteString("goairix stack check --json       # 运行工作区架构与规范体检\n")
	sb.WriteString("goairix stack build --dry-run --json  # 预览工作区全部或指定服务的容器镜像构建计划\n")
	sb.WriteString("goairix stack ide goland --open  # 生成 IDE 调试配置并打开工作区\n")
	sb.WriteString("```\n\n")
	sb.WriteString("## 自定义工作区说明\n\n")
	sb.WriteString("<!-- 可在本区域自由补充团队业务背景、全局领域边界、统一鉴权/错误码约定等；goairix 刷新拓扑时只会更新上方的 goairix:topology 标记块，不会覆盖此处内容。 -->\n")
	return sb.String()
}

func renderTopologyBlock(m Manifest, rows []agentServiceRow, edges []agentGRPCEdge) string {
	var sb strings.Builder
	sb.WriteString(agentTopologyStart + "\n")
	sb.WriteString("## 工作区概览与服务拓扑（自动维护）\n\n")
	sb.WriteString("> 此区块由 `goairix` 根据 `goairix.stack.yaml` 自动生成与更新，请勿手工修改标记块内的内容。\n\n")

	sb.WriteString("### 基本信息\n\n")
	fmt.Fprintf(&sb, "- 工作区名称：`%s`\n", m.Name)
	fmt.Fprintf(&sb, "- 目标 Go 版本：`%s`（首次检出或版本变更后运行 `goairix stack sync` 自动对齐本机 / `.go/` 工具链）\n", m.EffectiveGoVersion())
	if m.GoModulePrefix != "" {
		fmt.Fprintf(&sb, "- Go 模块前缀：`%s`\n", m.GoModulePrefix)
	}
	if m.GoProxy != "" {
		fmt.Fprintf(&sb, "- Go 代理：`%s`\n", m.GoProxy)
	}
	if m.Image != nil {
		var imgParts []string
		if m.Image.Registry != "" {
			imgParts = append(imgParts, "registry=`"+m.Image.Registry+"`")
		}
		if m.Image.Format != "" {
			imgParts = append(imgParts, "format=`"+m.Image.Format+"`")
		}
		if len(m.Image.Platforms) > 0 {
			imgParts = append(imgParts, "platforms=`"+strings.Join(m.Image.Platforms, ",")+"`")
		}
		if m.Image.BuilderImage != "" {
			imgParts = append(imgParts, "builderImage=`"+m.Image.BuilderImage+"`")
		}
		if m.Image.RuntimeImage != "" {
			imgParts = append(imgParts, "runtimeImage=`"+m.Image.RuntimeImage+"`")
		}
		if len(imgParts) > 0 {
			fmt.Fprintf(&sb, "- 镜像构建（`goairix stack build`）：%s\n", strings.Join(imgParts, "，"))
		}
	}
	if m.GatewayEnabled() {
		prefixNote := ""
		if rp := m.Gateway.EffectiveRoutePrefix(); rp != "" {
			prefixNote = fmt.Sprintf("，全局前缀：`%s`", rp)
		}
		fmt.Fprintf(&sb, "- 托管网关：`http://%s`（目录：`%s`，发现模式：`%s`，配置模式：`%s`%s）\n",
			m.Gateway.EffectiveListen(),
			filepath.ToSlash(m.Gateway.source().Path),
			m.Gateway.EffectiveDiscovery(),
			m.EffectiveGatewayConfigMode(),
			prefixNote,
		)
	} else {
		sb.WriteString("- 托管网关：未启用\n")
	}

	sb.WriteString("\n### 基础设施中间件\n\n")
	infraItems := describeEnabledInfra(m)
	if len(infraItems) == 0 {
		sb.WriteString("- 未启用本地中间件（纯静态本机直连模式）\n")
	} else {
		for _, line := range infraItems {
			sb.WriteString("- " + line + "\n")
		}
	}

	sb.WriteString("\n### 服务列表\n\n")
	if len(rows) == 0 {
		sb.WriteString("暂未注册业务服务。运行 `goairix stack service new <name>` 新建服务，或 `goairix stack service add <dir>` 挂载已有服务后，此表将自动更新。\n")
	} else {
		sb.WriteString("| 服务别名 | 源码目录 | Go 模块 | 组件 | 网关路由 | 配置模式 | 服务内指南 |\n")
		sb.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, r := range rows {
			mod := "-"
			if r.Module != "" {
				mod = "`" + r.Module + "`"
			}
			comps := "-"
			if len(r.Components) > 0 {
				comps = "`" + strings.Join(r.Components, ", ") + "`"
			}
			route := "-"
			if r.Route != "" {
				fullPrefix := strings.TrimRight(r.Route, "/")
				if m.GatewayEnabled() {
					fullPrefix = m.Gateway.EffectiveRoutePrefix() + fullPrefix
				}
				route = "`" + fullPrefix + "/*`"
			}
			guide := fmt.Sprintf("[`%s/AGENTS.md`](%s/AGENTS.md)", r.RelPath, r.RelPath)
			fmt.Fprintf(&sb, "| `%s` | `%s` | %s | %s | %s | `%s` | %s |\n",
				r.Alias, r.RelPath, mod, comps, route, r.ConfigMode, guide)
		}
	}

	sb.WriteString("\n### 服务拓扑\n\n")
	sb.WriteString("```text\n")
	if m.GatewayEnabled() {
		gwHeader := fmt.Sprintf("Gateway (http://%s, discovery=%s", m.Gateway.EffectiveListen(), m.Gateway.EffectiveDiscovery())
		if rp := m.Gateway.EffectiveRoutePrefix(); rp != "" {
			gwHeader += ", routePrefix=" + rp
		}
		sb.WriteString(gwHeader + ")\n")
		routed := make([]agentServiceRow, 0, len(rows))
		for _, r := range rows {
			if r.Route != "" {
				routed = append(routed, r)
			}
		}
		if len(routed) == 0 {
			sb.WriteString("  └── (暂无网关路由)\n")
		} else {
			for i, r := range routed {
				branch := "├──"
				if i == len(routed)-1 {
					branch = "└──"
				}
				fullPrefix := m.Gateway.EffectiveRoutePrefix() + strings.TrimRight(r.Route, "/")
				fmt.Fprintf(&sb, "  %s %s/* -> %s (%s)\n", branch, fullPrefix, r.Alias, r.RelPath)
			}
		}
	} else {
		sb.WriteString("Services (direct access, gateway disabled)\n")
		if len(rows) == 0 {
			sb.WriteString("  └── (暂无服务)\n")
		} else {
			for i, r := range rows {
				branch := "├──"
				if i == len(rows)-1 {
					branch = "└──"
				}
				fmt.Fprintf(&sb, "  %s %s (%s)\n", branch, r.Alias, r.RelPath)
			}
		}
	}
	if len(edges) > 0 {
		sb.WriteString("\ngRPC Calls\n")
		for i, e := range edges {
			branch := "├──"
			if i == len(edges)-1 {
				branch = "└──"
			}
			fmt.Fprintf(&sb, "  %s %s -> %s [%s]\n", branch, e.From, e.To, e.Mode)
		}
	}
	sb.WriteString("```\n")

	if len(edges) > 0 {
		sb.WriteString("\n#### 服务间 gRPC 调用关系\n\n")
		sb.WriteString("| 调用方 | 目标服务 | 发现/连接方式 | 调用说明 |\n")
		sb.WriteString("| --- | --- | --- | --- |\n")
		for _, e := range edges {
			fmt.Fprintf(&sb, "| `%s` | `%s` | `%s` | %s |\n", e.From, e.To, e.Mode, e.Note)
		}
	}

	sb.WriteString("\n" + agentTopologyEnd)
	return sb.String()
}

func portOrDefault(p, fallback int) int {
	if p > 0 {
		return p
	}
	return fallback
}

func describeEnabledInfra(m Manifest) []string {
	var items []string
	if m.EtcdEnabled() {
		port := 2379
		uiPort := 18090
		if m.Infra != nil && m.Infra.Etcd != nil {
			port = portOrDefault(m.Infra.Etcd.Port, port)
			uiPort = portOrDefault(m.Infra.Etcd.UIPort, uiPort)
		}
		line := fmt.Sprintf("`etcd`：`127.0.0.1:%d`（配置前缀：`%s/config/`，gRPC 发现前缀：`%s`，HTTP 发现前缀：`%s`）",
			port, m.EffectiveKeyPrefix(), m.GRPCRegistryPrefix(), m.HTTPRegistryPrefix())
		if m.EtcdUIEnabled() {
			line += fmt.Sprintf("；管理台 `etcd-manager`：`http://127.0.0.1:%d`", uiPort)
		}
		items = append(items, line)
	}
	if m.PostgresEnabled() {
		pg := m.Infra.Postgres
		mode := "本地 Docker"
		if !m.PostgresLocal() {
			mode = "外部实例"
		}
		items = append(items, fmt.Sprintf("`postgres`：`%s:%d`（%s，默认按服务名自动建库）", pg.EffectiveHost(), portOrDefault(pg.Port, 5432), mode))
	}
	if m.MySQLEnabled() {
		my := m.Infra.MySQL
		mode := "本地 Docker"
		if !m.MySQLLocal() {
			mode = "外部实例"
		}
		items = append(items, fmt.Sprintf("`mysql`：`%s:%d`（%s，默认按服务名自动建库）", my.EffectiveHost(), portOrDefault(my.Port, 3306), mode))
	}
	if m.RedisEnabled() {
		rd := m.Infra.Redis
		mode := "本地 Docker"
		if !m.RedisLocal() {
			mode = "外部实例"
		}
		items = append(items, fmt.Sprintf("`redis`：`%s:%d`（%s）", rd.EffectiveHost(), portOrDefault(rd.Port, 6379), mode))
	}
	if m.RabbitMQEnabled() {
		mq := m.Infra.RabbitMQ
		if m.RabbitMQLocal() {
			items = append(items, fmt.Sprintf("`rabbitmq`：`%s:%d`（管理台：`http://127.0.0.1:%d`）",
				mq.EffectiveHost(), portOrDefault(mq.Port, 5672), portOrDefault(mq.UIPort, 15672)))
		} else {
			items = append(items, fmt.Sprintf("`rabbitmq`：`%s:%d`（外部实例）", mq.EffectiveHost(), portOrDefault(mq.Port, 5672)))
		}
	}
	if m.MinIOEnabled() {
		mi := m.Infra.MinIO
		if m.MinIOLocal() {
			items = append(items, fmt.Sprintf("`minio`：`%s:%d`（控制台：`http://127.0.0.1:%d`）",
				mi.EffectiveHost(), portOrDefault(mi.Port, 9000), portOrDefault(mi.UIPort, 9001)))
		} else {
			items = append(items, fmt.Sprintf("`minio`：`%s:%d`（外部实例）", mi.EffectiveHost(), portOrDefault(mi.Port, 9000)))
		}
	}
	return items
}

func spliceTopologySection(existing, section string) string {
	startIdx := strings.Index(existing, agentTopologyStart)
	endIdx := strings.Index(existing, agentTopologyEnd)
	if startIdx >= 0 && endIdx > startIdx {
		return existing[:startIdx] + section + existing[endIdx+len(agentTopologyEnd):]
	}
	trimmed := strings.TrimRight(existing, "\n")
	if trimmed == "" {
		return section + "\n"
	}
	return trimmed + "\n\n" + section + "\n"
}
