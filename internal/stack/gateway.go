package stack

import (
	"context"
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

func gatewayRoutes(p Plan) ([]byte, error) {
	routes := []map[string]any{}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if h == nil || h.Route == nil {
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
	cfg := map[string]any{"server": map[string]string{"listen": ":8080"}}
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
			if s.Binding.HTTP == nil || s.Binding.HTTP.Route == nil {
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
	out, err := yaml.Marshal(cfg)
	return out, mount, err
}

func addGatewayCompose(root string, p Plan, services map[string]map[string]any, network, builder string) error {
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
	services["gateway"] = map[string]any{"image": "goairix-local/gateway:" + gatewayCommit[:12] + "-" + digest([]byte(builder))[:12], "build": map[string]any{"context": "https://github.com/goairix/gateway.git#" + gatewayCommit, "dockerfile": "deploy/docker/gateway.Dockerfile", "args": map[string]string{"GO_IMAGE": builder}}, "ports": []any{map[string]any{"host_ip": host, "published": port, "target": 8080}}, "volumes": append(env.Volumes, file+":/etc/gateway/gateway.yaml:ro"), "environment": env.Environment}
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
