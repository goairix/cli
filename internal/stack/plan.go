package stack

import (
	"fmt"
	"strings"
)

// Plan keeps the offline view and runtime rendering on the same inputs.
type Plan struct {
	Manifest        Manifest
	Services        []ServicePlan
	composeServices []string
	lockPresent     bool
}

type ServicePlan struct {
	Alias, Path, Name, Module string
	Config                    []byte
	HTTPPort, GRPCPort        int
	HTTPEnabled, GRPCEnabled  bool
	Binding                   Service
	// Environment contains only deployment-owned, non-secret startup values.
	Environment map[string]string
	Volumes     []string
	SecretRefs  map[string]string // Container variable to host variable name.
}

// BuildPlan performs no network operations and never writes into a project.
func BuildPlan(root string, m Manifest) (Plan, error) {
	return buildPlan(root, m, resolveService)
}

func buildPlan(root string, m Manifest, resolve func(string, string, Service, Manifest) (ServicePlan, error)) (Plan, error) {
	plan := Plan{Manifest: m}
	if err := m.Validate(); err != nil {
		return plan, err
	}
	if err := CheckRuntimePlan(root, m); err != nil {
		return plan, err
	}
	if err := ValidateManifestKeyUses(m); err != nil {
		return plan, err
	}
	var err error
	plan.lockPresent, err = checkPlanLock(root)
	if err != nil {
		return plan, err
	}
	plan.composeServices, err = planComposeServices(m)
	if err != nil {
		return plan, err
	}
	if err := checkPlanPorts(m); err != nil {
		return plan, err
	}
	for _, alias := range keys(m.Services) {
		svc, err := resolve(root, alias, m.Services[alias], m)
		if err != nil {
			return plan, fmt.Errorf("services.%s: %w", alias, err)
		}
		for _, existing := range plan.Services {
			if overlaps(existing.Path, svc.Path) || existing.Module == svc.Module || existing.Name == svc.Name {
				return plan, fmt.Errorf("service identity conflict between %s and %s", existing.Alias, alias)
			}
			if existing.Binding.HTTP != nil && svc.Binding.HTTP != nil && existing.Binding.HTTP.Route != nil && svc.Binding.HTTP.Route != nil && existing.Binding.HTTP.Route.Prefix == svc.Binding.HTTP.Route.Prefix {
				return plan, fmt.Errorf("HTTP route conflict between %s and %s", existing.Alias, alias)
			}
		}
		plan.Services = append(plan.Services, svc)
	}
	return plan, nil
}

func (p Plan) String() string {
	var out strings.Builder
	fmt.Fprintf(&out, "Stack: %s\n", p.Manifest.Name)
	if p.lockPresent {
		fmt.Fprintln(&out, "Images: reuse goairix.stack.lock; platform and availability require online verification")
	} else {
		fmt.Fprintln(&out, "Images: resolve and write goairix.stack.lock during up")
	}
	if len(p.composeServices) > 0 {
		fmt.Fprintf(&out, "Compose services: %s\n", strings.Join(p.composeServices, ", "))
	}
	for _, name := range keys(p.Manifest.Backends) {
		b := p.Manifest.Backends[name]
		fmt.Fprintf(&out, "Backend %s: %s %s", name, b.Mode, b.Driver)
		if b.Mode == "managed" {
			fmt.Fprintf(&out, " (%d members)", b.Members)
		} else {
			fmt.Fprintf(&out, " (cluster %s, %d endpoints; requires online verification)", b.ClusterID, len(b.Endpoints))
		}
		out.WriteByte('\n')
	}
	if g := p.Manifest.Gateway; g != nil {
		fmt.Fprintf(&out, "Gateway: %s, routes=%s, discovery=%s\n", g.Mode, g.RoutesFrom.Type, g.Discovery)
		if g.Listen != "" {
			fmt.Fprintf(&out, "  listen %s\n", g.Listen)
		}
		if g.Mode == "external" {
			fmt.Fprintf(&out, "  entry %s\n", g.BaseURL)
		}
		if g.RoutesFrom.Type == "etcd" {
			fmt.Fprintf(&out, "  route document %s on %s\n", g.RoutesFrom.Key, g.RoutesFrom.Backend)
		}
	}
	if c := p.Manifest.ConfigCenter; c != nil {
		fmt.Fprintf(&out, "Configuration: backend=%s, publish prefix=%s\n", c.Backend, c.KeyPrefix)
	}
	if r := p.Manifest.Registry; r != nil {
		for _, protocol := range []struct {
			name string
			b    *RegistryBinding
		}{{"HTTP", r.HTTP}, {"gRPC", r.GRPC}} {
			if protocol.b != nil {
				fmt.Fprintf(&out, "%s registry: backend=%s, prefix=%s\n", protocol.name, protocol.b.Backend, protocol.b.Prefix)
			}
		}
	}
	for _, s := range p.Services {
		fmt.Fprintf(&out, "Service %s: %s (%s)\n", s.Alias, s.Name, s.Path)
		cfg := s.Binding.ConfigFile
		if cfg == "" {
			cfg = "configs/config.yaml"
		}
		fmt.Fprintf(&out, "  configuration from %s\n", cfg)
		if s.Binding.EnvFile != "" {
			fmt.Fprintf(&out, "  environment from %s\n", s.Binding.EnvFile)
		}
		for _, key := range keys(s.SecretRefs) {
			fmt.Fprintf(&out, "  credential %s from $%s\n", key, s.SecretRefs[key])
		}
		for _, key := range keys(s.Binding.GRPCClients) {
			dst := s.Binding.GRPCClients[key]
			address := dst.Address
			if dst.Mode == "discovery" {
				address = dst.ServiceName
			}
			fmt.Fprintf(&out, "  gRPC target %s: %s %s\n", key, dst.Mode, address)
		}
		if s.GRPCEnabled {
			fmt.Fprintf(&out, "  gRPC registration: %t\n", s.Binding.GRPC != nil && s.Binding.GRPC.Register)
		}
		if s.HTTPEnabled {
			fmt.Fprintf(&out, "  HTTP port %d\n", s.HTTPPort)
		}
		if s.GRPCEnabled {
			fmt.Fprintf(&out, "  gRPC port %d\n", s.GRPCPort)
		}
		if h := s.Binding.HTTP; h != nil {
			if h.Route != nil {
				fmt.Fprintf(&out, "  route %s -> %s\n", h.Route.Prefix, s.Name)
			}
			if h.Publish != "" {
				fmt.Fprintf(&out, "  publish %s\n", h.Publish)
			}
		}
		if s.Binding.ConfigKey != "" {
			fmt.Fprintf(&out, "  config %s\n", s.Binding.ConfigKey)
		}
	}
	return out.String()
}
