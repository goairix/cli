package stack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// The default gateway commit is pinned so a fresh local checkout is reproducible.
const (
	gatewayVersion             = "v1.0.0"
	gatewayCommit              = "d3715b8b82d2a6e44512d3f6f3895cc948e6c403"
	gatewayRepo                = "https://github.com/goairix/gateway.git"
	gatewayExampleDigest       = "0ba1efc09c1fab5a3dd21af75c9407ba987069d4cabfe8a58e2d21520d533439"
	legacyGatewayExampleDigest = "1f802dff3923dae090c8ec5d986fedaa2cbf90dd13db7c8ada6d10a0629307cc"
)

func isDefaultGatewayExampleDigest(sum string) bool {
	return sum == gatewayExampleDigest || sum == legacyGatewayExampleDigest
}

func (g *Gateway) source() Service {
	s := Service{Path: g.Path, Repo: g.Repo, Branch: g.Branch}
	if s.Path == "" {
		s.Path = "gateway"
	}
	if s.Repo == "" {
		s.Repo = gatewayRepo
		s.Branch = gatewayVersion
	}
	return s
}

func resolveGateway(root string, g *Gateway, services []ServicePlan) (*ServicePlan, error) {
	s := g.source()
	name := servicePath(root, s.Path)
	path, err := canonicalPath(name)
	if err != nil {
		return nil, err
	}
	for _, svc := range services {
		if overlaps(path, svc.Path) {
			return nil, locale.Errorf(
				"gateway directory %s overlaps service %s; set gateway.path to a separate directory",
				"网关源码目录 %s 与服务 %s 重叠，请将 gateway.path 指向独立目录",
				s.Path, svc.Alias,
			)
		}
	}
	stackRoot, err := canonicalPath(root)
	if err != nil {
		return nil, err
	}
	p := &ServicePlan{Alias: "gateway", Path: path, Binding: s}
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		p.PendingClone = true
		_, err = cloneDestination(stackRoot, s.Path)
		return p, err
	} else if err != nil {
		return nil, err
	}
	if _, err := serviceRelativePath(stackRoot, path); err != nil {
		return nil, err
	}
	if err := checkAttachmentAncestors(path, stackRoot); err != nil {
		return nil, err
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	p.Config, err = regularFile(dir, "gateway.yaml")
	if err != nil {
		return nil, err
	}
	return p, nil
}

// SynthesizeGatewayConfig produces the full gateway YAML (for local runs or etcd sync) and the
// bootstrap runtime YAML passed via -config to the host-native gateway process.
// Static upstreams point directly to 127.0.0.1:<assignedHTTPPort>; registry mode points to local etcd.
func SynthesizeGatewayConfig(p WorkspacePlan, ports AllocatedPorts) (fullYAML, runtimeYAML []byte, err error) {
	m := p.Manifest
	g := m.Gateway
	routes := []any{}
	for _, s := range p.Services {
		if s.PendingClone || s.Binding.Route == nil {
			continue
		}
		routes = append(routes, map[string]any{
			"name":         s.Alias,
			"prefix":       s.Binding.Route.Prefix,
			"strip_prefix": s.Binding.Route.StripPrefix,
			"service":      s.Name,
			"middleware":   map[string]any{"auth": map[string]any{"mode": "none"}},
		})
	}
	serverCfg := map[string]any{"listen": g.EffectiveListen()}
	if rp := g.EffectiveRoutePrefix(); rp != "" {
		serverCfg["route_prefix"] = rp
	}
	cfg := map[string]any{
		"server": serverCfg,
		"routes": routes,
	}
	etcdURL := fmt.Sprintf("http://127.0.0.1:%d", ports.Etcd)
	if g.EffectiveDiscovery() == "registry" {
		cfg["discovery"] = map[string]any{
			"type": "etcd",
			"etcd": map[string]any{
				"endpoints": []string{etcdURL},
				"prefix":    m.HTTPRegistryPrefix(),
				"username":  "",
				"password":  "",
			},
		}
	} else {
		services := map[string]any{}
		for _, s := range p.Services {
			if !serviceExposedOnGateway(p, s) {
				continue
			}
			sp := ports.Services[s.Alias]
			if sp.HTTP == 0 {
				continue
			}
			services[s.Name] = []any{map[string]any{"host": "127.0.0.1", "port": sp.HTTP, "weight": 1}}
		}
		cfg["discovery"] = map[string]any{
			"type":   "static",
			"static": map[string]any{"services": services},
		}
	}
	if p.Gateway != nil && len(p.Gateway.Config) > 0 {
		cfg, err = mergeGatewayConfig(p.Gateway.Config, cfg, g)
		if err != nil {
			return nil, nil, err
		}
	}
	// Ensure Viper decodes an empty static service map instead of dropping it.
	if disc, ok := cfg["discovery"].(map[string]any); ok {
		if static, ok := disc["static"].(map[string]any); ok {
			if svcs, ok := static["services"].(map[string]any); ok && len(svcs) == 0 {
				static["services"] = []any{}
			}
		}
	}
	fullYAML, err = marshalYAML2(cfg)
	if err != nil {
		return nil, nil, err
	}
	if m.EffectiveGatewayConfigMode() == "etcd" {
		bootstrap := map[string]any{
			"config_center": map[string]any{
				"type": "etcd",
				"etcd": map[string]any{
					"endpoints": []string{etcdURL},
					"key":       m.GatewayConfigKey(),
					"username":  "",
					"password":  "",
				},
			},
		}
		runtimeYAML, err = marshalYAML2(bootstrap)
		if err != nil {
			return nil, nil, err
		}
		return fullYAML, runtimeYAML, nil
	}
	return fullYAML, fullYAML, nil
}

// AddGateway enables and writes a managed local HTTP gateway into goairix.stack.yaml.
// It fails if a gateway is already enabled in the workspace.
func AddGateway(root string, g Gateway) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	if m.GatewayEnabled() {
		return locale.Errorf(
			"gateway is already configured in %s (remove it first or edit %s directly)",
			"%s 中已配置托管网关（请先执行 `goairix stack gateway remove` 或直接编辑 %s）",
			ManifestFile, ManifestFile,
		)
	}
	g.Enabled = true
	if strings.TrimSpace(g.Path) == "" {
		g.Path = "./gateway"
	}
	if strings.TrimSpace(g.Listen) == "" {
		g.Listen = DefaultGatewayListen
	}
	rp, err := NormalizeGatewayRoutePrefix(g.RoutePrefix)
	if err != nil {
		return err
	}
	g.RoutePrefix = rp
	if strings.TrimSpace(g.Discovery) == "" {
		if m.EtcdEnabled() {
			g.Discovery = "registry"
		} else {
			g.Discovery = "static"
		}
	}
	if strings.TrimSpace(g.ConfigMode) == "" {
		if m.EtcdEnabled() {
			g.ConfigMode = "etcd"
		} else {
			g.ConfigMode = "local"
		}
	}
	source := g.source().Path
	checkout, err := canonicalPath(servicePath(root, source))
	if err != nil {
		return err
	}
	relative, err := serviceRelativePath(root, checkout)
	if err != nil {
		return err
	}
	if filepath.IsLocal(relative) && !filepath.IsLocal(source) {
		g.Path = relative
	}
	m.Gateway = &g
	if _, err := PreviewPlan(root, m); err != nil {
		return err
	}
	if err := saveManifest(root, m); err != nil {
		return err
	}
	if sr, err := os.OpenRoot(root); err == nil {
		defer func() { _ = sr.Close() }()
		_ = ignoreNewService(sr, relative, true)
	}
	_, _, _ = SyncWorkspaceGoWork(root)
	_ = SyncWorkspaceAgentDocs(root)
	RefreshExistingIDEConfigs(root)
	return nil
}

// RemoveGateway disables/removes the managed HTTP gateway from goairix.stack.yaml (keeping source directory on disk).
func RemoveGateway(root string) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	if !m.GatewayEnabled() {
		return locale.Errorf("no gateway is configured in %s", "%s 中未配置托管网关", ManifestFile)
	}
	m.Gateway = nil
	if err := saveManifest(root, m); err != nil {
		return err
	}
	_, _, _ = SyncWorkspaceGoWork(root)
	_ = SyncWorkspaceAgentDocs(root)
	RefreshExistingIDEConfigs(root)
	return nil
}
