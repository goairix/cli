package stack

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/stack/helper/wire"
	registryetcd "github.com/goairix/registry/backend/etcd"
)

// KeyUse binds the consumer's wire key to its actual etcd cluster.
type KeyUse struct{ ClusterID, Kind, Owner, Key string }

func inConfigDirectory(prefix, key string) bool {
	dir := strings.TrimRight(prefix, "/")
	return dir != "" && strings.HasPrefix(key, dir+"/") && len(key) > len(dir)+1
}

func effectivePrefix(kind, ns string) string {
	if kind == "grpc" {
		ns = strings.Trim(ns, "/")
		if ns == "" {
			ns = "grpc"
		}
		return "/" + ns + "/"
	}
	if ns == "" {
		return "/services/"
	}
	if strings.HasSuffix(ns, "/") {
		return ns
	}
	return ns + "/"
}

func registryUse(k KeyUse) bool { return k.Kind == "http" || k.Kind == "grpc" }

func ValidateKeyUses(uses []KeyUse) error {
	groups := map[string][]KeyUse{}
	for _, u := range uses {
		id := u.ClusterID
		if n, err := strconv.ParseUint(id, 16, 64); err == nil {
			id = strconv.FormatUint(n, 16)
		}
		if id == "" {
			return fmt.Errorf("%s: missing cluster identity", u.Owner)
		}
		switch u.Kind {
		case "http", "grpc":
			ns := effectivePrefix(u.Kind, u.Key)
			// Check the namespace even when the other protocol is disabled.
			if u.Kind == "http" {
				if err := registryetcd.ValidatePrefixes(ns, wire.MarkerPrefix); err != nil {
					return fmt.Errorf("cluster %s %s %q conflicts with reserved %q: %w", id, u.Owner, ns, wire.MarkerPrefix, err)
				}
			} else if err := registryetcd.ValidatePrefixes(wire.MarkerPrefix, ns); err != nil {
				return fmt.Errorf("cluster %s %s %q conflicts with reserved %q: %w", id, u.Owner, ns, wire.MarkerPrefix, err)
			}
		case "config", "routes":
			if u.Key == "" || strings.HasPrefix(u.Key, wire.MarkerPrefix) {
				return fmt.Errorf("cluster %s %s %q conflicts with reserved %q", id, u.Owner, u.Key, wire.MarkerPrefix)
			}
		default:
			return fmt.Errorf("cluster %s: unknown use %q", id, u.Kind)
		}
		for _, prev := range groups[id] {
			collision := false
			switch {
			case registryUse(prev) && registryUse(u):
				if prev.Kind != u.Kind {
					h, g := prev, u
					if g.Kind == "http" {
						h, g = g, h
					}
					collision = registryetcd.ValidatePrefixes(h.Key, g.Key) != nil
				} else {
					a, b := path.Clean("/"+effectivePrefix(u.Kind, u.Key))+"/", path.Clean("/"+effectivePrefix(prev.Kind, prev.Key))+"/"
					collision = strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
				}
			case registryUse(prev):
				collision = strings.HasPrefix(u.Key, effectivePrefix(prev.Kind, prev.Key))
			case registryUse(u):
				collision = strings.HasPrefix(prev.Key, effectivePrefix(u.Kind, u.Key))
			default:
				collision = prev.Key == u.Key
			}
			if collision {
				return fmt.Errorf("cluster %s: %s %s %q conflicts with %s %s %q", id, prev.Owner, prev.Kind, prev.Key, u.Owner, u.Kind, u.Key)
			}
		}
		groups[id] = append(groups[id], u)
	}
	return nil
}

func keyUses(m Manifest, ids map[string]string) []KeyUse {
	var uses []KeyUse
	add := func(backend, kind, owner, key string) { uses = append(uses, KeyUse{ids[backend], kind, owner, key}) }
	if c := m.ConfigCenter; c != nil {
		for _, name := range keys(m.Services) {
			if s := m.Services[name]; s.ConfigKey != "" {
				add(c.Backend, "config", name, s.ConfigKey)
			}
		}
	}
	if g := m.Gateway; g != nil && g.RoutesFrom.Type == "etcd" {
		add(g.RoutesFrom.Backend, "routes", "gateway", g.RoutesFrom.Key)
	}
	if reg := m.Registry; reg != nil {
		if b := reg.HTTP; b != nil {
			add(b.Backend, "http", "registry.http", b.Prefix)
		}
		if b := reg.GRPC; b != nil {
			add(b.Backend, "grpc", "registry.grpc", b.Prefix)
		}
	}
	return uses
}

func ValidateManifestKeyUses(m Manifest) error {
	check := func(name, purpose string, auth Auth) error {
		b := m.Backends[name]
		if b.Mode != "external" {
			return nil
		}
		if err := wire.ValidateEndpointURLs(b.Endpoints, auth != (Auth{}) || b.Auth != (Auth{}) || b.TLS.CAFile != ""); err != nil {
			return fmt.Errorf("%s on backend %s: %w", purpose, name, err)
		}
		return nil
	}
	if c := m.ConfigCenter; c != nil {
		if err := check(c.Backend, "config read", c.Auth); err != nil {
			return err
		}
		if err := check(c.Backend, "config publish", c.PublishAuth); err != nil {
			return err
		}
	}
	if routes := m.Gateway; routes != nil && routes.RoutesFrom.Type == "etcd" {
		b := routes.RoutesFrom
		if err := check(b.Backend, "gateway route read", b.Auth); err != nil {
			return err
		}
		if err := check(b.Backend, "gateway config publish", b.PublishAuth); err != nil {
			return err
		}
	}
	if reg := m.Registry; reg != nil {
		for _, v := range []struct {
			protocol string
			b        *RegistryBinding
		}{{"http", reg.HTTP}, {"grpc", reg.GRPC}} {
			if v.b == nil {
				continue
			}
			if err := check(v.b.Backend, v.protocol+" register", v.b.Auth); err != nil {
				return err
			}
			if err := check(v.b.Backend, v.protocol+" discovery", v.b.ReadAuth); err != nil {
				return err
			}
		}
	}
	ids := map[string]string{}
	for name, b := range m.Backends {
		ids[name] = b.ClusterID
		if b.Mode == "managed" {
			ids[name] = "managed:" + name
		}
	}
	return ValidateKeyUses(keyUses(m, ids))
}
