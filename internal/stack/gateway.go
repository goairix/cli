package stack

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

// gatewayCommit is the peeled, immutable source of the published gateway v0.3.0.
const gatewayCommit = "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d"

const gatewayRepo = "https://github.com/goairix/gateway.git"

// The official v0.3.0 file contains example credentials and routes that old stacks never enabled.
const gatewayExampleDigest = "1f802dff3923dae090c8ec5d986fedaa2cbf90dd13db7c8ada6d10a0629307cc"

func (g *Gateway) source() Service {
	s := Service{Path: g.Path, Repo: g.Repo, Branch: g.Branch, Build: &Build{Dockerfile: "deploy/docker/gateway.Dockerfile"}}
	if s.Path == "" {
		s.Path = "gateway"
	}
	if s.Repo == "" {
		s.Repo = gatewayRepo
		s.Branch = "v0.3.0"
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

func gatewayRoutes(p Plan) ([]byte, error) {
	routes := []map[string]any{}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if s.PendingClone || h == nil || h.Route == nil {
			continue
		}
		routes = append(routes, map[string]any{"name": s.Alias, "prefix": h.Route.Prefix, "strip_prefix": h.Route.StripPrefix, "service": s.Name, "middleware": map[string]any{"auth": map[string]string{"mode": "none"}}})
	}
	return yaml.Marshal(map[string]any{"routes": routes})
}

func gatewayBootstrap(root string, p Plan) ([]byte, ServicePlan, error) {
	m := p.Manifest
	g := m.Gateway
	mount := ServicePlan{Environment: map[string]string{}, SecretRefs: map[string]string{}}
	mount.Environment["GATEWAY_SERVER_LISTEN"] = ":8080"
	mount.Environment["CONFIG_CENTER_TYPE"] = "static"
	mount.Environment["GATEWAY_DISCOVERY_TYPE"] = "static"
	cfg := map[string]any{"server": map[string]any{"listen": ":8080"}}
	routes, e := gatewayRoutes(p)
	if e != nil {
		return nil, mount, e
	}
	if g.RoutesFrom.Type == "file" {
		d, err := decodeDocument(routes)
		if err != nil {
			return nil, mount, err
		}
		cfg["routes"] = d["routes"]
	} else {
		b := g.RoutesFrom
		mount.Environment["CONFIG_CENTER_TYPE"] = "etcd"
		mount.Environment["CONFIG_CENTER_ETCD_ENDPOINTS"] = strings.Join(backendURLs(m, b.Backend), ",")
		mount.Environment["CONFIG_CENTER_ETCD_KEY"] = b.Key
		cfg["config_center"] = map[string]any{"type": "etcd", "etcd": map[string]any{"endpoints": backendURLs(m, b.Backend), "key": b.Key, "username": "", "password": ""}}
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
			host, port := s.Alias, s.HTTPPort
			if g.Mode == "external" {
				h, n, err := net.SplitHostPort(s.Binding.HTTP.Publish)
				if err != nil {
					return nil, mount, err
				}
				host = h
				port, err = strconv.Atoi(n)
				if err != nil {
					return nil, mount, err
				}
			}
			services[s.Name] = []any{map[string]any{"host": host, "port": port, "weight": 1}}
		}
		cfg["discovery"] = map[string]any{"type": "static", "static": map[string]any{"services": services}}
	}
	if p.gateway != nil {
		cfg, e = mergeGatewayConfig(p.gateway.Config, cfg, g)
		if e != nil {
			return nil, mount, e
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
	out, err := yaml.Marshal(cfg)
	return out, mount, err
}

func (r *runtimeState) renderGateway(p Plan, services map[string]map[string]any, lock imageLock) error {
	if p.gateway == nil || p.gateway.PendingClone {
		return errors.New("gateway checkout is missing; run stack up")
	}
	root := r.root
	data, env, err := gatewayBootstrap(root, p)
	if err != nil {
		return err
	}
	file, err := immutableConfig(filepath.Join(root, ".goairix"), "gateway", data)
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
	r := EtcdRuntime{Network: network, Backends: managed, Networks: map[string]string{}}
	if g := m.Gateway; g != nil && g.Mode == "external" && m.Network != nil {
		if m.Registry != nil && m.Registry.HTTP != nil {
			r.Networks["gateway http discovery"] = m.Network.External
			for a, s := range m.Services {
				if s.HTTP != nil && s.HTTP.Route != nil {
					r.Networks[a+" http register"] = m.Network.External
				}
			}
		}
		r.Networks["gateway route read"] = m.Network.External
	}
	var err error
	r.HelperImage, err = BuildEtcdHelper(ctx, builder)
	return r, err
}

func prepareStackRuntime(ctx context.Context, root string, p Plan, network, builder string, managed map[string]Backend) error {
	m := p.Manifest
	var routes []byte
	if g := m.Gateway; g != nil {
		var err error
		routes, err = gatewayRoutes(p)
		if err != nil {
			return err
		}
		if g.Mode == "external" {
			doc, _, err := gatewayBootstrap(root, p)
			if err != nil {
				return err
			}
			body, err := decodeDocument(doc)
			if err != nil {
				return err
			}
			delete(body, "server")
			delete(body, "config_center")
			// Only the maintainer of an external gateway may install these routes.
			routeDoc, _ := decodeDocument(routes)
			body["routes"] = routeDoc["routes"]
			if g.Discovery == "registry" {
				delete(body, "discovery")
			}
			fragment, err := yaml.Marshal(body)
			if err != nil {
				return err
			}
			if err = saveFile(filepath.Join(root, ".goairix", "gateway-routes.yaml"), fragment); err != nil {
				return err
			}
		}
	}
	if len(m.Backends) == 0 {
		return checkExternalRoutes(ctx, root, p, EtcdRuntime{})
	}
	r, err := etcdRuntime(ctx, m, network, builder, managed)
	if err != nil {
		return err
	}
	if err = VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	if err = checkExternalRoutes(ctx, root, p, r); err != nil {
		return err
	}
	return SeedStackDocuments(ctx, root, m, r, routes)
}

func Publish(ctx context.Context, root, alias, file string, lang locale.Language, preview func(string) error) error {
	return WithStackLock(ctx, root, func() error {
		m, err := Load(root)
		if err != nil {
			return err
		}
		if _, err = BuildPlan(root, m); err != nil {
			return err
		}
		if m.Services[alias].ConfigKey == "" {
			return fmt.Errorf(lang.Text("service %s has no configKey", "服务 %s 未绑定 configKey"), alias)
		}
		network, builder, managed, err := RuntimeInputs(ctx, root)
		if err != nil {
			return err
		}
		runtime, err := etcdRuntime(ctx, m, network, builder, managed)
		if err != nil {
			return err
		}
		return PublishStackConfig(ctx, root, alias, file, runtime, lang, preview)
	})
}
