package cli

import (
	"fmt"
	"strings"

	"github.com/goairix/cli/internal/stack"
)

func (p *stackPrompts) yes(label string, defaultYes bool) bool {
	fallback := "no"
	if defaultYes {
		fallback = "yes"
	}
	switch strings.ToLower(p.ask(label+" (yes/no)", fallback)) {
	case "yes", "y":
		return true
	case "no", "n":
		return false
	default:
		if p.err == nil {
			p.err = fmt.Errorf("%s: expected yes or no", label)
		}
		return false
	}
}

// attachBindings displays the real stack keys before accepting or editing a service's bindings.
func (p *stackPrompts) attachBindings(a stack.ServiceAttachment, tty bool) (stack.Service, error) {
	s := a.Binding
	title := "Stack defaults"
	if a.Registered {
		title = "Saved bindings"
	}
	if err := p.showBindings(title, a, s); err != nil {
		return s, err
	}
	if a.Registered || !tty || !p.yes("Customize these bindings?", false) {
		return s, p.err
	}
	if s.ConfigKey != "" {
		if p.yes("Read remote configuration?", true) {
			s.ConfigKey = p.ask("Configuration key", s.ConfigKey)
		} else {
			s.ConfigKey = ""
		}
	}
	if a.HTTPEnabled {
		publish := p.ask("HTTP host:port to publish (empty to skip)", "")
		var route *stack.Route
		g := a.Manifest.Gateway
		externalStatic := g != nil && g.Mode == "external" && g.Discovery == "static"
		if (s.HTTP != nil || externalStatic && publish != "") && p.yes("Enable gateway routing?", true) {
			route = &stack.Route{
				Prefix:      p.ask("Gateway HTTP route prefix", "/api/"+a.Alias),
				StripPrefix: p.yes("Strip route prefix?", true),
			}
		}
		s.HTTP = nil
		if route != nil || publish != "" {
			s.HTTP = &stack.HTTPBinding{Route: route, Publish: publish}
		}
	}
	if s.GRPC != nil && !p.yes("Register the gRPC listener?", s.GRPC.Register) {
		s.GRPC = nil
	}
	if a.HasGRPCClient {
		p.grpcTargets(&s)
	}
	s.EnvFile = p.ask("Environment file relative to stack (optional)", "")
	if p.err != nil {
		return s, p.err
	}
	return s, p.showBindings("Selected bindings", a, s)
}

func (p *stackPrompts) showBindings(title string, a stack.ServiceAttachment, s stack.Service) error {
	var out strings.Builder
	fmt.Fprintf(&out, "%s for %s (app.name: %s)\n", title, a.Alias, a.Name)
	if s.ConfigKey == "" {
		fmt.Fprintln(&out, "  Configuration: local")
	} else {
		fmt.Fprintf(&out, "  Configuration: %s, key %s\n", a.Manifest.ConfigCenter.Backend, s.ConfigKey)
	}
	g := a.Manifest.Gateway
	if s.HTTP == nil || s.HTTP.Route == nil {
		fmt.Fprint(&out, "  Gateway: off")
		if a.GatewayNote != "" {
			fmt.Fprintf(&out, " (%s)", a.GatewayNote)
		}
		fmt.Fprintln(&out)
	} else {
		fmt.Fprintf(&out, "  Gateway: %s, %s route %s -> %s (strip prefix: %t)\n",
			g.Mode, g.Discovery, s.HTTP.Route.Prefix, a.Name, s.HTTP.Route.StripPrefix)
		if g.RoutesFrom.Type == "etcd" {
			fmt.Fprintf(&out, "  Route document: %s, key %s\n", g.RoutesFrom.Backend, g.RoutesFrom.Key)
		}
		if g.Discovery == "registry" {
			r := a.Manifest.Registry.HTTP
			fmt.Fprintf(&out, "  HTTP registry: %s, prefix %s\n", r.Backend, r.Prefix)
		}
	}
	if s.HTTP != nil && s.HTTP.Publish != "" {
		fmt.Fprintf(&out, "  HTTP publish: %s\n", s.HTTP.Publish)
	}
	if s.GRPC != nil && s.GRPC.Register {
		r := a.Manifest.Registry.GRPC
		fmt.Fprintf(&out, "  gRPC registry: %s, prefix %s\n", r.Backend, r.Prefix)
	} else {
		fmt.Fprintln(&out, "  gRPC registration: off")
	}
	_, err := fmt.Fprint(p.output, out.String())
	return err
}
