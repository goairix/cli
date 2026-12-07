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

// attachBindings displays the real stack keys before accepting or editing a service's bindings.
func (p *stackPrompts) attachBindings(a stack.ServiceAttachment, tty bool) (stack.Service, error) {
	s := a.Binding
	title := p.lang.Text("Stack defaults", "stack 默认绑定")
	if a.Registered {
		title = p.lang.Text("Saved bindings", "已保存的绑定")
	}
	if err := p.showBindings(title, a, s); err != nil {
		return s, err
	}
	if a.Registered || !tty || !p.yes(p.lang.Text("Customize these bindings?", "自定义这些绑定？"), false) {
		return s, p.err
	}
	if s.ConfigKey != "" {
		if p.yes(p.lang.Text("Read remote configuration?", "读取远程配置？"), true) {
			s.ConfigKey = p.ask(p.lang.Text("Configuration key", "配置键"), s.ConfigKey)
		} else {
			s.ConfigKey = ""
		}
	}
	if a.HTTPEnabled {
		publish := p.ask(p.lang.Text("HTTP host address to publish (e.g. 127.0.0.1:8081, leave empty for container networking only)", "HTTP 宿主机发布地址（如 127.0.0.1:8081，留空仅通过容器网络访问）"), "")
		var route *stack.Route
		g := a.Manifest.Gateway
		externalStatic := g != nil && g.Mode == "external" && g.Discovery == "static"
		if (s.HTTP != nil || externalStatic && publish != "") && p.yes(p.lang.Text("Enable gateway routing?", "启用网关路由？"), true) {
			route = &stack.Route{
				Prefix:      p.ask(p.lang.Text("Gateway HTTP route prefix", "网关 HTTP 路由前缀"), "/api/"+a.Alias),
				StripPrefix: p.yes(p.lang.Text("Strip route prefix?", "转发时移除路由前缀？"), true),
			}
		}
		s.HTTP = nil
		if route != nil || publish != "" {
			s.HTTP = &stack.HTTPBinding{Route: route, Publish: publish}
		}
	}
	if s.GRPC != nil && !p.yes(p.lang.Text("Register the gRPC listener?", "注册 gRPC 服务？"), s.GRPC.Register) {
		s.GRPC = nil
	}
	if a.HasGRPCClient {
		p.grpcTargets(&s)
	}
	s.EnvFile = p.ask(p.lang.Text("Environment file relative to stack (optional)", "环境变量文件（相对于 stack 目录，可选）"), "")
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
	if s.ConfigKey == "" {
		fmt.Fprintln(&out, p.lang.Text("  Configuration: local", "  配置来源：本地"))
	} else {
		fmt.Fprintf(&out, p.lang.Text("  Configuration: %s, key %s\n", "  配置来源：%s，配置键 %s\n"), a.Manifest.ConfigCenter.Backend, s.ConfigKey)
	}
	g := a.Manifest.Gateway
	if s.HTTP == nil || s.HTTP.Route == nil {
		fmt.Fprint(&out, p.lang.Text("  Gateway: off", "  网关：关闭"))
		if note := a.GatewayNote.In(p.lang); note != "" {
			fmt.Fprintf(&out, " (%s)", note)
		}
		fmt.Fprintln(&out)
	} else {
		fmt.Fprintf(&out, p.lang.Text("  Gateway: %s, %s route %s -> %s (strip prefix: %t)\n", "  网关：%s，%s 路由 %s -> %s（移除前缀：%t）\n"),
			g.Mode, g.Discovery, s.HTTP.Route.Prefix, a.Name, s.HTTP.Route.StripPrefix)
		if g.ConfigFrom.Type == "etcd" {
			fmt.Fprintf(&out, p.lang.Text("  Gateway configuration: %s, key %s\n", "  网关配置：%s，配置键 %s\n"), g.ConfigFrom.Backend, g.ConfigFrom.Key)
		}
		if g.Discovery == "registry" {
			r := a.Manifest.Registry.HTTP
			fmt.Fprintf(&out, p.lang.Text("  HTTP registry: %s, prefix %s\n", "  HTTP 注册中心：%s，前缀 %s\n"), r.Backend, r.Prefix)
		}
	}
	if a.HTTPEnabled {
		fmt.Fprintf(&out, "  %s\n", s.HTTP.PortDescription(a.HTTPPort, p.lang))
	}
	if s.GRPC != nil && s.GRPC.Register {
		r := a.Manifest.Registry.GRPC
		fmt.Fprintf(&out, p.lang.Text("  gRPC registry: %s, prefix %s\n", "  gRPC 注册中心：%s，前缀 %s\n"), r.Backend, r.Prefix)
	} else {
		fmt.Fprintln(&out, p.lang.Text("  gRPC registration: off", "  gRPC 注册：关闭"))
	}
	_, err := fmt.Fprint(p.output, out.String())
	return err
}
