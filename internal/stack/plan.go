package stack

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// Plan keeps the offline view and runtime rendering on the same inputs.
type Plan struct {
	Manifest        Manifest
	Services        []ServicePlan
	composeServices []string
	lockPresent     bool
	gateway         *ServicePlan
}

type ServicePlan struct {
	Alias, Path, Name, Module string
	Config, Bootstrap         []byte
	HTTPPort, GRPCPort        int
	HTTPEnabled, GRPCEnabled  bool
	PendingClone              bool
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

type serviceResolver func(string, string, Service, Manifest) (ServicePlan, error)

func buildPlan(root string, m Manifest, resolve serviceResolver) (Plan, error) {
	return buildPlanForSources(root, m, m, resolve)
}

// sources selects checkouts to resolve. Validate bindings against the full manifest.
func buildPlanForSources(root string, m, sources Manifest, resolve serviceResolver) (Plan, error) {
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
	for _, alias := range keys(sources.Services) {
		svc, err := resolve(root, alias, sources.Services[alias], m)
		if err != nil {
			return plan, locale.Errorf("services.%s: %w", "services.%s：%w", alias, err)
		}
		if err := plan.addService(svc); err != nil {
			return plan, err
		}
	}
	if g := sources.Gateway; g != nil && g.Mode == "managed" {
		plan.gateway, err = resolveGateway(root, g, plan.Services)
		if err != nil {
			return plan, fmt.Errorf("gateway: %w", err)
		}
	}
	if plan.gateway != nil && !plan.gateway.PendingClone {
		if _, _, err := gatewayBootstrap(root, plan); err != nil {
			return plan, fmt.Errorf("gateway: %w", err)
		}
	}
	return plan, nil
}

func (p *Plan) addService(s ServicePlan) error {
	for _, other := range p.Services {
		if overlaps(other.Path, s.Path) || other.Module != "" && other.Module == s.Module || other.Name != "" && other.Name == s.Name {
			return locale.Errorf("service identity conflict between %s and %s", "服务 %s 与 %s 的标识冲突", other.Alias, s.Alias)
		}
		a, b := other.Binding.HTTP, s.Binding.HTTP
		if a != nil && b != nil && a.Route != nil && b.Route != nil && a.Route.Prefix == b.Route.Prefix {
			return locale.Errorf("HTTP route conflict between %s and %s", "服务 %s 与 %s 的 HTTP 路由冲突", other.Alias, s.Alias)
		}
	}
	p.Services = append(p.Services, s)
	return nil
}

func (p *Plan) String() string {
	return p.Description(locale.English)
}

// PortDescription shows the HTTP listener and its optional host mapping for an enabled service.
func (h *HTTPBinding) PortDescription(port int, lang locale.Language) string {
	if h != nil && h.Publish != "" {
		return fmt.Sprintf(lang.Text("HTTP: host %s -> container port %d", "HTTP：宿主机 %s → 容器端口 %d"), h.Publish, port)
	}
	return fmt.Sprintf(lang.Text("HTTP: container port %d (no host port published)", "HTTP：容器端口 %d（未发布到宿主机）"), port)
}

// Description renders the offline plan in the requested language.
func (p *Plan) Description(lang locale.Language) string {
	var out strings.Builder
	fmt.Fprintf(&out, lang.Text("Stack: %s\n", "部署环境：%s\n"), p.Manifest.Name)
	if p.lockPresent {
		fmt.Fprintln(&out, lang.Text("Images: reuse goairix.stack.lock; platform and availability require online verification", "镜像：复用 goairix.stack.lock，平台和可用性需联网验证"))
	} else {
		fmt.Fprintln(&out, lang.Text("Images: resolve and write goairix.stack.lock during up", "镜像：执行 stack up 时解析并写入 goairix.stack.lock"))
	}
	if len(p.composeServices) > 0 {
		fmt.Fprintf(&out, lang.Text("Compose services: %s\n", "Compose 服务：%s\n"), strings.Join(p.composeServices, ", "))
	}
	for _, name := range keys(p.Manifest.Backends) {
		b := p.Manifest.Backends[name]
		fmt.Fprintf(&out, lang.Text("Backend %s: %s %s", "后端 %s：%s %s"), name, b.Mode, b.Driver)
		if b.Mode == "managed" {
			fmt.Fprintf(&out, lang.Text(" (%d members)", "（%d 个节点）"), b.Members)
		} else {
			fmt.Fprintf(&out, lang.Text(" (cluster %s, %d endpoints; requires online verification)", "（集群 %s，%d 个端点，需联网验证）"), b.ClusterID, len(b.Endpoints))
		}
		out.WriteByte('\n')
	}
	if g := p.Manifest.Gateway; g != nil {
		fmt.Fprintf(&out, lang.Text("Gateway: %s\n  upstream discovery: %s\n", "网关：%s\n  上游发现：%s\n"), g.Mode, g.Discovery)
		if p.gateway != nil {
			if p.gateway.PendingClone {
				fmt.Fprintf(&out, lang.Text("  clone %s (%s) into %s during up\n", "  启动时将 %s（%s）克隆到 %s\n"), p.gateway.Binding.Repo, p.gateway.Binding.Branch, p.gateway.Path)
			} else {
				fmt.Fprintf(&out, lang.Text("  build local source %s\n", "  从本地源码构建 %s\n"), p.gateway.Path)
			}
		}
		if g.Listen != "" {
			fmt.Fprintf(&out, lang.Text("  listen %s\n", "  监听地址 %s\n"), g.Listen)
		}
		if g.Mode == "external" {
			fmt.Fprintf(&out, lang.Text("  entry %s (operator-managed)\n", "  入口地址 %s（由运营方管理）\n"), g.BaseURL)
		} else {
			fmt.Fprintf(&out, lang.Text("  project configuration: %s\n", "  项目配置文件：%s\n"), filepath.Join(g.source().Path, "gateway.yaml"))
		}
		if g.ConfigFrom.Type == "etcd" {
			fmt.Fprintf(&out, lang.Text("  full configuration: etcd key %s on %s\n", "  完整配置：etcd 键 %s，后端 %s\n"), g.ConfigFrom.Key, g.ConfigFrom.Backend)
		} else if g.Mode == "managed" {
			fmt.Fprintln(&out, lang.Text("  full configuration: assembled file /etc/gateway/gateway.yaml", "  完整配置：组装后挂载到 /etc/gateway/gateway.yaml"))
		} else if g.ConfigFrom.File != "" {
			fmt.Fprintf(&out, lang.Text("  full configuration: operator file %s\n", "  完整配置：运营方提供的文件 %s\n"), g.ConfigFrom.File)
		} else {
			fmt.Fprintln(&out, lang.Text("  full configuration: operator file not supplied", "  完整配置：运营方未提供配置文件"))
		}
	}
	if c := p.Manifest.ConfigCenter; c != nil {
		fmt.Fprintf(&out, lang.Text("Configuration: backend=%s, publish prefix=%s\n", "配置中心：后端=%s，发布前缀=%s\n"), c.Backend, c.KeyPrefix)
	}
	if r := p.Manifest.Registry; r != nil {
		for _, protocol := range []struct {
			name string
			b    *RegistryBinding
		}{{"HTTP", r.HTTP}, {"gRPC", r.GRPC}} {
			if protocol.b != nil {
				fmt.Fprintf(&out, lang.Text("%s registry: backend=%s, prefix=%s\n", "%s 注册中心：后端=%s，前缀=%s\n"), protocol.name, protocol.b.Backend, protocol.b.Prefix)
			}
		}
	}
	for _, s := range p.Services {
		if s.PendingClone {
			fmt.Fprintf(&out, lang.Text("Service %s: clone branch %s into %s during up\n", "服务 %s：启动时将分支 %s 克隆到 %s\n"), s.Alias, s.Binding.Branch, s.Path)
		} else {
			fmt.Fprintf(&out, lang.Text("Service %s: %s (%s)\n", "服务 %s：%s（%s）\n"), s.Alias, s.Name, s.Path)
		}
		cfg := s.Binding.ConfigFile
		if cfg == "" {
			cfg = "configs/config.yaml"
		}
		fmt.Fprintf(&out, lang.Text("  project configuration: %s\n", "  项目配置文件：%s\n"), cfg)
		if seed := s.Binding.SeedFile; seed != "" {
			fmt.Fprintf(&out, lang.Text("  initialization overlay: %s\n", "  初始化时合并配置文件：%s\n"), seed)
		}
		if key := s.Binding.ConfigKey; key != "" {
			fmt.Fprintf(&out, lang.Text("  full configuration: etcd key %s\n", "  完整配置：etcd 键 %s\n"), key)
		} else {
			fmt.Fprintln(&out, lang.Text("  full configuration: assembled file /run/goairix/config.yaml", "  完整配置：组装后挂载到 /run/goairix/config.yaml"))
		}
		if s.PendingClone {
			continue
		}
		if s.Binding.EnvFile != "" {
			fmt.Fprintf(&out, lang.Text("  environment from %s\n", "  环境变量文件 %s\n"), s.Binding.EnvFile)
		}
		for _, key := range keys(s.SecretRefs) {
			fmt.Fprintf(&out, lang.Text("  credential %s from $%s\n", "  凭据 %s 来自 $%s\n"), key, s.SecretRefs[key])
		}
		for _, key := range keys(s.Binding.GRPCClients) {
			dst := s.Binding.GRPCClients[key]
			address := dst.Address
			if dst.Mode == "discovery" {
				address = dst.ServiceName
			}
			fmt.Fprintf(&out, lang.Text("  gRPC target %s: %s %s\n", "  gRPC 目标 %s：%s %s\n"), key, dst.Mode, address)
		}
		if s.GRPCEnabled {
			fmt.Fprintf(&out, lang.Text("  gRPC registration: %t\n", "  gRPC 注册：%t\n"), s.Binding.GRPC != nil && s.Binding.GRPC.Register)
		}
		if s.HTTPEnabled {
			fmt.Fprintf(&out, "  %s\n", s.Binding.HTTP.PortDescription(s.HTTPPort, lang))
		}
		if s.GRPCEnabled {
			fmt.Fprintf(&out, lang.Text("  gRPC port %d\n", "  gRPC 端口 %d\n"), s.GRPCPort)
		}
		if h := s.Binding.HTTP; h != nil {
			if h.Route != nil {
				fmt.Fprintf(&out, lang.Text("  route %s -> %s\n", "  路由 %s -> %s\n"), h.Route.Prefix, s.Name)
			}
		}
	}
	return out.String()
}
