package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// RouteProbe describes a read-only business endpoint the operator explicitly selected for status.
type RouteProbe struct {
	Path      string `yaml:"path"`
	Contains  string `yaml:"contains"`
	BearerEnv string `yaml:"bearerEnv,omitempty"`
}

func validRouteProbe(route *Route, p *RouteProbe) bool {
	if route == nil || p.Contains == "" || len(p.Contains) > 4096 || p.BearerEnv != "" && !validEnvName.MatchString(p.BearerEnv) {
		return false
	}
	u, err := url.ParseRequestURI(p.Path)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawPath != "" || strings.ContainsAny(u.Path, "\\") || path.Clean(u.Path) != u.Path {
		return false
	}
	prefix := strings.TrimRight(route.Prefix, "/")
	return u.Path == prefix || strings.HasPrefix(u.Path, prefix+"/")
}

func gatewayProbe(ctx context.Context, base string, p RouteProbe) string {
	u, err := url.Parse(base)
	if err != nil {
		return "invalid gateway URL"
	}
	relative, err := url.ParseRequestURI(p.Path)
	if err != nil {
		return "invalid probe path"
	}
	u.Path = strings.TrimRight(u.Path, "/") + relative.Path
	u.RawQuery = relative.RawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "invalid probe"
	}
	if p.BearerEnv != "" {
		if u.Scheme != "https" {
			return "unverified (bearer probe requires HTTPS)"
		}
		token := os.Getenv(p.BearerEnv)
		if token == "" {
			return "unverified (missing bearer credential)"
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "unverified (gateway unreachable)"
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("unverified (HTTP %d)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || !bytes.Contains(data, []byte(p.Contains)) {
		return "unverified (expected upstream response absent)"
	}
	return fmt.Sprintf("verified (HTTP %d, expected upstream response)", resp.StatusCode)
}

func reportGatewayProbes(ctx context.Context, m Manifest) string {
	if m.Gateway == nil {
		return "gateway forwarding: disabled\n"
	}
	g := m.Gateway
	base := g.BaseURL
	if g.Mode == "managed" {
		base = "http://" + g.Listen
	}
	var out strings.Builder
	for _, alias := range keys(m.Services) {
		h := m.Services[alias].HTTP
		if h == nil || h.Route == nil {
			continue
		}
		result := "unverified (no read-only probe configured)"
		if h.Probe != nil && validRouteProbe(h.Route, h.Probe) {
			result = gatewayProbe(ctx, base, *h.Probe)
		}
		fmt.Fprintf(&out, "%s gateway forwarding %s: %s\n", g.Mode, alias, result)
	}
	if out.Len() == 0 {
		return g.Mode + " gateway forwarding: no service routes\n"
	}
	return out.String()
}

func checkExternalRoutes(ctx context.Context, root string, p Plan, r EtcdRuntime) error {
	m := p.Manifest
	g := m.Gateway
	if g == nil {
		return nil
	}
	source := g.RoutesFrom
	var targets map[string]RouteTarget
	switch {
	case source.Type == "etcd":
		if g.Mode == "managed" && m.Backends[source.Backend].Mode == "managed" {
			return nil
		}
		backend, err := r.backend(m, source.Backend)
		if err != nil {
			return err
		}
		targets, _, err = ReadRouteTargets(ctx, EndpointBinding{Root: root, BackendName: source.Backend, Purpose: "gateway route read", Key: source.Key, Backend: backend, Auth: source.Auth, Runtime: r})
		if err != nil {
			return err
		}
	case g.Mode == "external" && source.File != "":
		dir, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		defer func() { _ = dir.Close() }()
		b, err := regularFile(dir, source.File)
		if err != nil {
			return err
		}
		var input struct {
			Routes []struct {
				Prefix, Service string
				Strip           bool `yaml:"strip_prefix"`
			}
		}
		if err = yaml.Unmarshal(b, &input); err != nil {
			return errors.New("invalid operator-supplied external gateway route file")
		}
		targets = map[string]RouteTarget{}
		for _, t := range input.Routes {
			if _, exists := targets[t.Prefix]; exists {
				return fmt.Errorf("duplicate external route prefix %q", t.Prefix)
			}
			targets[t.Prefix] = RouteTarget{Prefix: t.Prefix, Service: t.Service, StripPrefix: t.Strip}
		}
	}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if h == nil || h.Route == nil {
			continue
		}
		t, found := targets[h.Route.Prefix]
		if !found {
			if g.Mode == "external" && g.Discovery == "registry" && g.Pools[s.Name] == "join" || g.Mode == "managed" && source.Type == "etcd" && m.Backends[source.Backend].Mode == "external" {
				return fmt.Errorf("cannot verify route %s targets %s; supply the gateway operator's current route document", h.Route.Prefix, s.Name)
			}
			continue
		}
		if t.Service != s.Name || t.StripPrefix != h.Route.StripPrefix {
			return fmt.Errorf("external route %s differs from the declared service or prefix handling", h.Route.Prefix)
		}
	}
	return nil
}
