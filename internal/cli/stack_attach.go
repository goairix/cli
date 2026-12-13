package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

func (p *stackPrompts) yes(label string, defaultYes bool) bool {
	fallback := p.lang.Text("no", "否")
	if defaultYes {
		fallback = p.lang.Text("yes", "是")
	}
	for {
		if p.err != nil {
			return false
		}
		switch strings.ToLower(p.ask(label+p.lang.Text(" (yes/no)", "（是/否）"), fallback)) {
		case "yes", "y", "是":
			return true
		case "no", "n", "否":
			return false
		default:
			if p.err != nil {
				return false
			}
			if _, werr := fmt.Fprintln(p.output, p.lang.Text("Please enter yes or no.", "请输入“是”或“否”。")); werr != nil {
				p.err = werr
				return false
			}
		}
	}
}

func (p *stackPrompts) attachBindings(a stack.ServiceAttachment, tty bool) (stack.Service, error) {
	s := a.Binding
	title := p.lang.Text("Workspace defaults", "工作区默认绑定")
	if a.Registered {
		title = p.lang.Text("Saved bindings", "已保存的绑定")
	}
	if err := p.showBindings(title, a, s); err != nil {
		return s, err
	}
	if a.Registered || !tty || !p.yes(p.lang.Text("Customize these bindings?", "自定义这些绑定？"), false) {
		return s, p.err
	}
	if a.Manifest.EtcdEnabled() && a.HasComponent("config-center") {
		if p.yes(p.lang.Text("Sync local config into local etcd?", "启动时自动同步本地配置到 etcd？"), s.EffectiveConfigMode() == "etcd") {
			s.ConfigMode = "etcd"
		} else {
			s.ConfigMode = ""
		}
	}
	if a.HTTPEnabled && a.Manifest.GatewayEnabled() {
		if p.yes(p.lang.Text("Expose route on local gateway?", "在本地网关暴露路由？"), s.Route != nil) {
			defPrefix := "/api/" + a.Alias
			if s.Route != nil && s.Route.Prefix != "" {
				defPrefix = s.Route.Prefix
			}
			prefix := p.askValidated(p.lang.Text("Gateway HTTP route prefix", "网关 HTTP 路由前缀"), defPrefix, func(v string) (string, error) {
				if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \t\r\n") {
					return "", locale.Errorf("route prefix %q must start with / and contain no whitespace (e.g. %s)", "网关路由前缀 %q 无效，必须以 / 开头且不能包含空白字符（例如 %s）", v, defPrefix)
				}
				return v, nil
			})
			s.Route = &stack.Route{
				Prefix:      prefix,
				StripPrefix: p.yes(p.lang.Text("Strip route prefix?", "转发时移除路由前缀？"), true),
			}
		} else {
			s.Route = nil
		}
	}
	if a.HasComponent("database") {
		curDB := strings.TrimSpace(s.Database)
		sharedDB := a.Manifest.SharedDatabaseName(a.EffectiveDatabaseDriver())
		var label string
		if sharedDB != "" {
			label = fmt.Sprintf(p.lang.Text(
				"Database name (empty = workspace shared DB %q)",
				"数据库名（留空复用工作区共享库 %q）",
			), sharedDB)
		} else {
			label = fmt.Sprintf(p.lang.Text(
				"Database name (empty = per-service DB %q)",
				"数据库名（留空使用独立库 %q）",
			), a.EffectiveDatabaseName())
		}
		s.Database = p.askValidated(label, curDB, func(v string) (string, error) {
			if v == "" {
				return "", nil
			}
			if err := stack.ValidateDatabaseName(v); err != nil {
				return "", err
			}
			return v, nil
		})
	}
	if a.HasGRPCClient && !a.Manifest.EtcdEnabled() {
		p.grpcTargets(a.Manifest, &s)
	}
	s.EnvFile = p.askValidated(p.lang.Text("Environment file relative to workspace (optional)", "环境变量文件（相对于工作区目录，可选）"), s.EnvFile, func(v string) (string, error) {
		if v != "" && !filepath.IsLocal(v) {
			return "", locale.Errorf("envFile %q must be a relative path inside the workspace", "环境变量文件 %q 必须是工作区内的相对路径", v)
		}
		return v, nil
	})
	if p.err != nil {
		return s, p.err
	}
	return s, p.showBindings(p.lang.Text("Selected bindings", "已选择的绑定"), a, s)
}

func (p *stackPrompts) showBindings(title string, a stack.ServiceAttachment, s stack.Service) error {
	var out strings.Builder
	fmt.Fprintf(&out, p.lang.Text("%s for %s (app.name: %s)\n", "%s — %s（app.name: %s）\n"), title, a.Alias, a.Name)
	if s.Repo != "" {
		fmt.Fprintf(&out, p.lang.Text("  Clone if missing: %s (%s)\n", "  缺失时克隆：%s（%s）\n"), s.Repo, s.Branch)
	}
	if s.EffectiveConfigMode() == "etcd" {
		fmt.Fprintf(&out, p.lang.Text("  Configuration: auto-sync to local etcd (%s)\n", "  配置模式：自动同步到本地 etcd（%s）\n"), a.Manifest.ConfigKey(a.Alias))
	} else {
		fmt.Fprintln(&out, p.lang.Text("  Configuration: local file", "  配置模式：本地文件"))
	}
	if s.Route == nil {
		fmt.Fprint(&out, p.lang.Text("  Gateway route: off", "  网关路由：关闭"))
		if note := a.GatewayNote.In(p.lang); note != "" {
			fmt.Fprintf(&out, " (%s)", note)
		}
		fmt.Fprintln(&out)
	} else {
		fmt.Fprintf(&out, p.lang.Text("  Gateway route: %s -> %s (strip prefix: %t)\n", "  网关路由：%s -> %s（移除前缀：%t）\n"),
			s.Route.Prefix, a.Name, s.Route.StripPrefix)
	}
	if a.HasComponent("database") {
		plan := a.ServicePlan
		plan.Binding = s
		driver := plan.EffectiveDatabaseDriver()
		dbName := plan.EffectiveDatabaseName()
		source := p.lang.Text("per-service", "按服务独立")
		switch {
		case strings.TrimSpace(s.Database) != "":
			source = p.lang.Text("service override", "服务指定")
		case strings.TrimSpace(plan.WorkspaceDatabase) != "":
			source = p.lang.Text("workspace shared", "工作区共享")
		}
		fmt.Fprintf(&out, p.lang.Text("  Database: %s / %s (%s)\n", "  数据库：%s / %s（%s）\n"), driver, dbName, source)
	}
	if a.HasGRPCClient && a.Manifest.EtcdEnabled() && len(s.GRPCClients) == 0 {
		fmt.Fprintln(&out, p.lang.Text(
			"  gRPC clients: auto-discovery via local etcd (zero-config)",
			"  gRPC 客户端：通过本地 etcd 自动服务发现（零配置）",
		))
	}
	_, err := fmt.Fprint(p.output, out.String())
	return err
}
