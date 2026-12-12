package stack

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// WorkspacePlan holds the resolved services and optional gateway for a local dev workspace.
type WorkspacePlan struct {
	Manifest Manifest
	Services []ServicePlan
	Gateway  *ServicePlan
}

// ServicePlan describes one resolved service checkout (or gateway) and its capabilities.
type ServicePlan struct {
	Alias         string
	Path          string
	Name          string // app.name from configs/config.yaml
	Module        string
	Components    []string
	Config        []byte // raw configs/config.yaml
	HTTPEnabled   bool
	GRPCEnabled   bool
	WSEnabled     bool
	HealthEnabled bool
	PendingClone  bool
	Binding       Service
}

// HasComponent reports whether the service includes the named scaffold component.
func (s ServicePlan) HasComponent(name string) bool {
	for _, c := range s.Components {
		if c == name {
			return true
		}
	}
	return false
}

// serviceModule derives the default Go module path from goModulePrefix and service name.
func (m Manifest) serviceModule(name string) string {
	prefix, err := NormalizeGoModulePrefix(m.GoModulePrefix)
	if err != nil || prefix == "" {
		return ""
	}
	return prefix + "/" + name
}

// decodeDocument accepts exactly one YAML mapping document.
func decodeDocument(b []byte) (map[string]any, error) {
	var doc map[string]any
	d := yaml.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	var trailing any
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) || doc == nil {
		return nil, errors.New("expected one YAML mapping")
	}
	return doc, nil
}

func at(doc map[string]any, path string) any {
	var v any = doc
	for _, key := range strings.Split(path, ".") {
		m, _ := v.(map[string]any)
		v = m[key]
	}
	return v
}

func put(doc map[string]any, path string, value any) error {
	parts := strings.Split(path, ".")
	for _, key := range parts[:len(parts)-1] {
		if doc[key] == nil {
			doc[key] = map[string]any{}
		}
		next, ok := doc[key].(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %s must be a mapping", path, key)
		}
		doc = next
	}
	doc[parts[len(parts)-1]] = value
	return nil
}

func boolSetting(v any, fallback bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return fallback
}

func resolveService(root, alias string, binding Service, m Manifest) (ServicePlan, error) {
	target, err := canonicalPath(servicePath(root, binding.Path))
	if err != nil {
		return ServicePlan{}, err
	}
	stackRoot, err := canonicalPath(root)
	if err != nil {
		return ServicePlan{}, err
	}
	if _, err := serviceRelativePath(stackRoot, target); err != nil {
		return ServicePlan{}, err
	}
	if err := checkAttachmentAncestors(target, stackRoot); err != nil {
		return ServicePlan{}, err
	}
	dir, err := os.OpenRoot(target)
	if err != nil {
		return ServicePlan{}, err
	}
	defer func() { _ = dir.Close() }()
	p, err := scaffold.ReadProject(dir)
	if err != nil {
		return ServicePlan{}, err
	}
	cfg, err := regularFile(dir, "configs/config.yaml")
	if err != nil {
		return ServicePlan{}, err
	}
	s := ServicePlan{
		Alias:      alias,
		Path:       target,
		Module:     p.Module,
		Components: p.Components,
		Binding:    binding,
	}
	if err := prepareBindings(root, p, cfg, &s, m); err != nil {
		return ServicePlan{}, err
	}
	return s, nil
}

func prepareBindings(root string, p scaffold.Project, cfg []byte, s *ServicePlan, m Manifest) error {
	doc, err := decodeDocument(cfg)
	if err != nil {
		return fmt.Errorf("configs/config.yaml: %w", err)
	}
	name, _ := at(doc, "app.name").(string)
	if strings.TrimSpace(name) == "" {
		return errors.New("configs/config.yaml: app.name is required")
	}
	s.Name = name
	s.Config = cfg
	s.Components = p.Components
	s.HTTPEnabled = p.Has("http") && boolSetting(at(doc, "server.http.enabled"), true)
	s.GRPCEnabled = p.Has("grpc-server") && boolSetting(at(doc, "server.grpc.enabled"), true)
	s.WSEnabled = p.Has("websocket") && boolSetting(at(doc, "server.websocket.enabled"), true)
	s.HealthEnabled = p.Has("health") && boolSetting(at(doc, "server.health.enabled"), true)

	if s.Binding.Route != nil && !s.HTTPEnabled {
		return locale.Errorf("service %s configures route but HTTP is disabled", "服务 %s 配置了路由但未启用 HTTP", s.Alias)
	}
	if m.GatewayEnabled() && m.Gateway.EffectiveDiscovery() == "registry" && s.Binding.Route != nil && !p.Has("gateway") {
		return locale.Errorf("service %s needs the gateway component for registry discovery", "服务 %s 使用 registry 模式网关时需要 gateway 组件", s.Alias)
	}
	if s.Binding.EffectiveConfigMode() == "etcd" && !p.Has("config-center") {
		return locale.Errorf("service %s sets configMode=etcd but lacks config-center component", "服务 %s 设置了 configMode: etcd 但缺少 config-center 组件", s.Alias)
	}
	if s.Binding.EnvFile != "" {
		if _, err := os.Stat(filepath.Join(root, s.Binding.EnvFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if s.Binding.OverrideFile != "" {
		b, err := os.ReadFile(filepath.Join(root, s.Binding.OverrideFile))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if _, err := decodeDocument(b); err != nil {
				return fmt.Errorf("%s: %w", s.Binding.OverrideFile, err)
			}
		}
	}
	return nil
}

type serviceResolver func(string, string, Service, Manifest) (ServicePlan, error)

// BuildPlan resolves all services and the optional gateway from local disk.
func BuildPlan(root string, m Manifest) (WorkspacePlan, error) {
	return buildWorkspacePlan(root, m, resolveService)
}

// PreviewPlan resolves existing checkouts and marks repo-backed missing ones as PendingClone.
func PreviewPlan(root string, m Manifest) (WorkspacePlan, error) {
	return buildWorkspacePlan(root, m, previewService)
}

func buildWorkspacePlan(root string, m Manifest, resolve serviceResolver) (WorkspacePlan, error) {
	plan := WorkspacePlan{Manifest: m}
	if err := m.Validate(); err != nil {
		return plan, err
	}
	for _, alias := range keys(m.Services) {
		svc, err := resolve(root, alias, m.Services[alias], m)
		if err != nil {
			return plan, locale.Errorf("services.%s: %w", "services.%s：%w", alias, err)
		}
		for _, other := range plan.Services {
			if overlaps(other.Path, svc.Path) || (other.Module != "" && other.Module == svc.Module) || (other.Name != "" && other.Name == svc.Name) {
				return plan, locale.Errorf("service identity conflict between %s and %s", "服务 %s 与 %s 的标识冲突", other.Alias, svc.Alias)
			}
		}
		plan.Services = append(plan.Services, svc)
	}
	if m.GatewayEnabled() {
		gw, err := resolveGateway(root, m.Gateway, plan.Services)
		if err != nil {
			return plan, fmt.Errorf("gateway: %w", err)
		}
		plan.Gateway = gw
	}
	return plan, nil
}

// SynthesizeServiceConfig merges the service's configs/config.yaml, optional overrideFile,
// and local workspace bindings (127.0.0.1 ports, local etcd endpoints, gRPC targets).
// It returns both the full merged YAML (used for local runs or etcd sync) and the bootstrap YAML
// passed via -config to the native process.
func SynthesizeServiceConfig(root string, p WorkspacePlan, s ServicePlan, ports AllocatedPorts) (fullYAML, runtimeYAML []byte, err error) {
	doc, err := decodeDocument(s.Config)
	if err != nil {
		return nil, nil, fmt.Errorf("services.%s configs/config.yaml: %w", s.Alias, err)
	}
	if s.Binding.OverrideFile != "" {
		overridePath := filepath.Join(root, s.Binding.OverrideFile)
		if b, readErr := os.ReadFile(overridePath); readErr == nil {
			over, decErr := decodeDocument(b)
			if decErr != nil {
				return nil, nil, fmt.Errorf("%s: %w", s.Binding.OverrideFile, decErr)
			}
			if err := overlayConfig(doc, over); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", s.Binding.OverrideFile, err)
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return nil, nil, readErr
		}
	}

	sp := ports.Services[s.Alias]
	if s.HTTPEnabled && sp.HTTP > 0 {
		if err := put(doc, "server.http.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.http.port", sp.HTTP); err != nil {
			return nil, nil, err
		}
	}
	if s.GRPCEnabled && sp.GRPC > 0 {
		if err := put(doc, "server.grpc.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.grpc.port", sp.GRPC); err != nil {
			return nil, nil, err
		}
	}
	if s.WSEnabled && sp.WS > 0 {
		if err := put(doc, "server.websocket.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.websocket.port", sp.WS); err != nil {
			return nil, nil, err
		}
	}
	if s.HealthEnabled && sp.Health > 0 {
		if err := put(doc, "server.health.port", sp.Health); err != nil {
			return nil, nil, err
		}
	}

	m := p.Manifest
	etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
	if s.HasComponent("gateway") {
		if m.GatewayEnabled() && m.Gateway.EffectiveDiscovery() == "registry" && s.Binding.Route != nil {
			_ = put(doc, "gateway.enabled", true)
			_ = put(doc, "gateway.type", "etcd")
			_ = put(doc, "gateway.etcd.endpoints", []string{etcdAddr})
			_ = put(doc, "gateway.etcd.prefix", m.HTTPRegistryPrefix())
			_ = put(doc, "gateway.etcd.username", "")
			_ = put(doc, "gateway.etcd.password", "")
		} else {
			_ = put(doc, "gateway.enabled", false)
		}
	}
	if s.HasComponent("registry") {
		if m.EtcdEnabled() {
			_ = put(doc, "etcd.grpc.addr", etcdAddr)
			_ = put(doc, "etcd.grpc.key_prefix", m.GRPCRegistryPrefix())
			_ = put(doc, "etcd.grpc.username", "")
			_ = put(doc, "etcd.grpc.password", "")
		} else {
			_ = put(doc, "etcd.grpc.enabled", false)
		}
	}
	if len(s.Binding.GRPCClients) > 0 {
		targets, _ := at(doc, "grpc_client.targets").(map[string]any)
		if targets == nil {
			targets = map[string]any{}
		}
		for _, clientKey := range keys(s.Binding.GRPCClients) {
			t := s.Binding.GRPCClients[clientKey]
			entry, _ := targets[clientKey].(map[string]any)
			if entry == nil {
				entry = map[string]any{}
			}
			switch {
			case t.Target != "":
				peerPorts, ok := ports.Services[t.Target]
				if !ok || peerPorts.GRPC == 0 {
					return nil, nil, locale.Errorf("grpcClients.%s target %q has no gRPC port", "grpcClients.%s 目标服务 %q 未启用 gRPC 端口", clientKey, t.Target)
				}
				entry["endpoint"] = fmt.Sprintf("127.0.0.1:%d", peerPorts.GRPC)
				delete(entry, "service_name")
			case t.Address != "":
				entry["endpoint"] = t.Address
				delete(entry, "service_name")
			case t.ServiceName != "":
				entry["service_name"] = t.ServiceName
				delete(entry, "endpoint")
			}
			targets[clientKey] = entry
		}
		if err := put(doc, "grpc_client.targets", targets); err != nil {
			return nil, nil, err
		}
	}

	// Ensure config_center matches local vs etcd mode cleanly.
	if s.HasComponent("config-center") {
		if s.Binding.EffectiveConfigMode() == "etcd" {
			_ = put(doc, "config_center.type", "etcd")
			_ = put(doc, "config_center.etcd.endpoints", []string{etcdAddr})
			_ = put(doc, "config_center.etcd.key", m.ConfigKey(s.Alias))
			_ = put(doc, "config_center.etcd.username", "")
			_ = put(doc, "config_center.etcd.password", "")
		} else {
			_ = put(doc, "config_center.type", "static")
		}
	}

	fullYAML, err = marshalYAML2(doc)
	if err != nil {
		return nil, nil, err
	}
	return fullYAML, fullYAML, nil
}

// ParseEnvFile reads simple KEY=VALUE lines from an optional workspace envFile.
func ParseEnvFile(path string) (map[string]string, error) {
	out := map[string]string{}
	if path == "" {
		return out, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNo)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			if unq, err := strconv.Unquote(v); err == nil {
				v = unq
			} else {
				v = v[1 : len(v)-1]
			}
		}
		if k != "" {
			out[k] = v
		}
	}
	return out, sc.Err()
}
