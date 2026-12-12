package cli

import (
	"fmt"
	"strings"

	"github.com/goairix/cli/internal/stack"
)

func (p *stackPrompts) yes(label string, defaultYes bool) bool {
	fallback := p.lang.Text("no", "否")
	if defaultYes {
		fallback = p.lang.Text("yes", "是")
	}
	switch strings.ToLower(p.ask(label+p.lang.Text(" (yes/no)", "（是/否）"), fallback)) {
	case "yes", "y", "是":
		return true
	case "no", "n", "否":
		return false
	default:
		if p.err == nil {
			p.err = fmt.Errorf(p.lang.Text("%s: expected yes or no", "%s 请输入“是”或“否”"), label)
		}
		return false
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
			s.Route = &stack.Route{
				Prefix:      p.ask(p.lang.Text("Gateway HTTP route prefix", "网关 HTTP 路由前缀"), defPrefix),
				StripPrefix: p.yes(p.lang.Text("Strip route prefix?", "转发时移除路由前缀？"), true),
			}
		} else {
			s.Route = nil
		}
	}
	if a.HasGRPCClient {
		p.grpcTargets(&s)
	}
	s.EnvFile = p.ask(p.lang.Text("Environment file relative to workspace (optional)", "环境变量文件（相对于工作区目录，可选）"), s.EnvFile)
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
	_, err := fmt.Fprint(p.output, out.String())
	return err
}
