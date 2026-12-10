package stack

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// The default gateway is pinned so a fresh checkout is reproducible.
const gatewayCommit = "fa8822978da58fbe8ad3786a2168e13294afbb98"

const legacyGatewayCommit = "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d"

const gatewayRepo = "https://github.com/goairix/gateway.git"

// The official v0.3.0 file contains example credentials and routes that old stacks never enabled.
const gatewayExampleDigest = "1f802dff3923dae090c8ec5d986fedaa2cbf90dd13db7c8ada6d10a0629307cc"

func (g *Gateway) discoveryType() string {
	if g.Discovery == "registry" {
		return "etcd"
	}
	return g.Discovery
}

func (g *Gateway) source() Service {
	s := Service{Path: g.Path, Repo: g.Repo, Branch: g.Branch, Build: &Build{Dockerfile: "deploy/docker/gateway.Dockerfile"}}
	if s.Path == "" {
		s.Path = "gateway"
	}
	if s.Repo == "" {
		s.Repo = gatewayRepo
		s.Branch = "v0.4.0"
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
	// Old stacks could assign gateway/ to a business service while the gateway was built remotely.
	for _, service := range services {
		if overlaps(path, service.Path) {
			return nil, locale.Errorf(
				"source directory %s overlaps service %s; set gateway.path to a separate directory",
				"源码目录 %s 与服务 %s 重叠，请将 gateway.path 指向独立目录",
				s.Path, service.Alias,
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
	if err := checkPlanBuild(*p); err != nil {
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

func gatewayBootstrap(root string, p Plan) ([]byte, ServicePlan, error) {
	m := p.Manifest
	g := m.Gateway
	mount := ServicePlan{Environment: map[string]string{}, SecretRefs: map[string]string{}}
	mount.Environment["GATEWAY_SERVER_LISTEN"] = ":8080"
	mount.Environment["CONFIG_CENTER_TYPE"] = "static"
	mount.Environment["GATEWAY_DISCOVERY_TYPE"] = "static"
	routes := []any{}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if s.PendingClone || h == nil || h.Route == nil {
			continue
		}
		routes = append(routes, map[string]any{"name": s.Alias, "prefix": h.Route.Prefix, "strip_prefix": h.Route.StripPrefix, "service": s.Name, "middleware": map[string]any{"auth": map[string]any{"mode": "none"}}})
	}
	cfg := map[string]any{"server": map[string]any{"listen": ":8080"}, "routes": routes}
	if g.ConfigFrom.Type == "etcd" {
		b := g.ConfigFrom
		mount.Environment["CONFIG_CENTER_TYPE"] = "etcd"
		mount.Environment["CONFIG_CENTER_ETCD_ENDPOINTS"] = strings.Join(backendURLs(m, b.Backend), ",")
		mount.Environment["CONFIG_CENTER_ETCD_KEY"] = b.Key
		mount.Environment["GOAIRIX_CONFIG_STATUS_FILE"] = configStatusFile
		if err := mount.bindBackend(root, m, b.Backend, b.Auth, "CONFIG_CENTER_ETCD"); err != nil {
			return nil, mount, err
		}
	}
	if g.Discovery == "registry" {
		b := m.Registry.HTTP
		mount.Environment["GATEWAY_DISCOVERY_TYPE"] = "etcd"
		mount.Environment["GATEWAY_DISCOVERY_ETCD_ENDPOINTS"] = strings.Join(backendURLs(m, b.Backend), ",")
		mount.Environment["GATEWAY_DISCOVERY_ETCD_PREFIX"] = b.Prefix
		auth := b.ReadAuth
		if auth == (Auth{}) {
			auth = b.Auth
		}
		cfg["discovery"] = map[string]any{"type": "etcd", "etcd": map[string]any{"endpoints": backendURLs(m, b.Backend), "prefix": b.Prefix, "username": "", "password": ""}}
		if err := mount.bindBackend(root, m, b.Backend, auth, "GATEWAY_DISCOVERY_ETCD"); err != nil {
			return nil, mount, err
		}
	} else {
		services := map[string]any{}
		for _, s := range p.Services {
			if s.PendingClone || s.Binding.HTTP == nil || s.Binding.HTTP.Route == nil {
				continue
			}
			services[s.Name] = []any{map[string]any{"host": s.Alias, "port": s.HTTPPort, "weight": 1}}
		}
		cfg["discovery"] = map[string]any{"type": "static", "static": map[string]any{"services": services}}
	}
	if p.gateway != nil {
		var err error
		cfg, err = mergeGatewayConfig(p.gateway.Config, cfg, g)
		if err != nil {
			return nil, mount, err
		}
	}
	// The gateway's Viper decoder drops an empty mapping; an empty sequence decodes to a real, empty static service map.
	if g.Mode == "managed" && g.Discovery == "static" {
		if upstreams, ok := at(cfg, "discovery.static.services").(map[string]any); ok && len(upstreams) == 0 {
			if err := put(cfg, "discovery.static.services", []any{}); err != nil {
				return nil, mount, err
			}
		}
	}
	err := mount.setConfig(cfg)
	return mount.Config, mount, err
}

func (r *runtimeState) renderGateway(p Plan, services map[string]map[string]any, lock imageLock) error {
	if p.gateway == nil || p.gateway.PendingClone {
		return errors.New("gateway checkout is missing; run stack up")
	}
	root := r.root
	_, env, err := gatewayBootstrap(root, p)
	if err != nil {
		return err
	}
	file, err := immutableConfig(filepath.Join(root, ".goairix"), "gateway", env.mountedConfig())
	if err != nil {
		return err
	}
	if err = os.Chmod(file, 0444); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(p.Manifest.Gateway.Listen)
	if err != nil {
		return err
	}
	rules, err := buildEnvRules(root, p.gateway.Path, p.Manifest.Services)
	if err != nil {
		return err
	}
	build, err := writeRecipe(r.dir, *p.gateway, lock, rules, true)
	if err != nil {
		return err
	}
	build["labels"] = map[string]string{ownerLabel: r.Owner}
	if err := env.mountConfigStatus(r.dir, "gateway"); err != nil {
		return err
	}
	services["gateway"] = map[string]any{
		"image":       "goairix-local/" + r.Owner[:20] + "-gateway",
		"build":       build,
		"ports":       []any{map[string]any{"host_ip": host, "published": port, "target": 8080}},
		"volumes":     append(env.Volumes, file+":/etc/gateway/gateway.yaml:ro"),
		"environment": env.Environment,
	}
	return nil
}

func etcdRuntime(ctx context.Context, m Manifest, network, builder string, managed map[string]Backend) (EtcdRuntime, error) {
	return etcdRuntimeWithHelper(ctx, m, network, builder, "", managed)
}

func etcdRuntimeWithHelper(ctx context.Context, m Manifest, network, builder, helperImage string, managed map[string]Backend) (EtcdRuntime, error) {
	r := EtcdRuntime{Network: network, HelperImage: helperImage, Backends: managed, Networks: map[string]string{}}
	if g := m.Gateway; g != nil && g.Mode == "external" && m.Network != nil {
		if m.Registry != nil && m.Registry.HTTP != nil {
			r.Networks["gateway http discovery"] = m.Network.External
			for a, s := range m.Services {
				if s.HTTP != nil && s.HTTP.Route != nil {
					r.Networks[a+" http register"] = m.Network.External
				}
			}
		}
		r.Networks[gatewayConfigRead] = m.Network.External
	}
	if r.HelperImage == "" {
		var err error
		r.HelperImage, err = BuildEtcdHelper(ctx, builder)
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

func prepareStackRuntime(ctx context.Context, root string, p Plan, network, builder string, managed map[string]Backend) (EtcdRuntime, error) {
	return prepareStackRuntimeWithHelper(ctx, root, p, network, builder, "", managed)
}

func prepareStackRuntimeWithHelper(ctx context.Context, root string, p Plan, network, builder, helperImage string, managed map[string]Backend) (EtcdRuntime, error) {
	m := p.Manifest
	if len(m.Backends) == 0 {
		return EtcdRuntime{}, checkExternalRoutes(ctx, root, p, EtcdRuntime{})
	}
	r, err := etcdRuntimeWithHelper(ctx, m, network, builder, helperImage, managed)
	if err != nil {
		return EtcdRuntime{}, err
	}
	if m.Gateway != nil && m.Gateway.Mode == "external" {
		// Reject incompatible operator routes before writing any service configuration.
		if err := checkExternalRoutes(ctx, root, p, r); err != nil {
			return EtcdRuntime{}, err
		}
	}
	return r, SeedStackDocuments(ctx, root, p, r)
}

func Publish(ctx context.Context, root, alias, file string, lang locale.Language, preview func(string) error) error {
	return WithStackLock(ctx, root, func() error {
		m, err := Load(root)
		if err != nil {
			return err
		}
		p, err := BuildPlan(root, m)
		if err != nil {
			return err
		}
		target, err := p.publishTarget(alias)
		if err != nil {
			return err
		}
		network, builder, managed, err := RuntimeInputs(ctx, root)
		if err != nil {
			return err
		}
		runtime, err := etcdRuntime(ctx, m, network, builder, managed)
		if err != nil {
			return err
		}
		return target.publishFile(ctx, root, alias, file, m, runtime, lang, preview)
	})
}

// GetConfig fetches the current remote YAML document from etcd for a service or gateway.
func GetConfig(ctx context.Context, root, alias, outFile string, force bool, out io.Writer) error {
	m, err := Load(root)
	if err != nil {
		return err
	}
	if _, err := readRemoteConfigTarget(m, alias); err != nil {
		return err
	}
	network, builder, managed, err := RuntimeInputs(ctx, root)
	if err != nil {
		return err
	}
	runtime, err := etcdRuntime(ctx, m, network, builder, managed)
	if err != nil {
		return err
	}
	return getStackConfig(ctx, root, alias, outFile, force, m, runtime, out)
}

// DiffConfig validates file against the stack contract and previews differences against etcd without writing.
func DiffConfig(ctx context.Context, root, alias, file string, lang locale.Language, out io.Writer) error {
	m, err := Load(root)
	if err != nil {
		return err
	}
	p, err := BuildPlan(root, m)
	if err != nil {
		return err
	}
	target, err := p.publishTarget(alias)
	if err != nil {
		return err
	}
	network, builder, managed, err := RuntimeInputs(ctx, root)
	if err != nil {
		return err
	}
	runtime, err := etcdRuntime(ctx, m, network, builder, managed)
	if err != nil {
		return err
	}
	return target.diffFile(ctx, root, alias, file, m, runtime, lang, out)
}
