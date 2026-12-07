package stack

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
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

func gatewayProbe(ctx context.Context, base string, p RouteProbe, lang locale.Language) string {
	u, err := url.Parse(base)
	if err != nil {
		return lang.Text("invalid gateway URL", "网关 URL 无效")
	}
	relative, err := url.ParseRequestURI(p.Path)
	if err != nil {
		return lang.Text("invalid probe path", "探测路径无效")
	}
	u.Path = strings.TrimRight(u.Path, "/") + relative.Path
	u.RawQuery = relative.RawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return lang.Text("invalid probe", "探测请求无效")
	}
	if p.BearerEnv != "" {
		if u.Scheme != "https" {
			return lang.Text("unverified (bearer probe requires HTTPS)", "尚未验证（携带令牌的探测需要 HTTPS）")
		}
		token := os.Getenv(p.BearerEnv)
		if token == "" {
			return lang.Text("unverified (missing bearer credential)", "尚未验证（缺少访问令牌）")
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return lang.Text("unverified (gateway unreachable)", "尚未验证（无法连接网关）")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf(lang.Text("unverified (HTTP %d)", "尚未验证（HTTP %d）"), resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || !bytes.Contains(data, []byte(p.Contains)) {
		return lang.Text("unverified (expected upstream response absent)", "尚未验证（缺少预期的上游响应）")
	}
	return fmt.Sprintf(lang.Text("verified (HTTP %d, expected upstream response)", "已验证（HTTP %d，收到预期的上游响应）"), resp.StatusCode)
}

func (r *runtimeState) managedGatewayPrefix(ctx context.Context, source map[string]string) (string, bool) {
	if raw := source["GATEWAY_SERVER_ROUTE_PREFIX"]; raw != "" {
		prefix, err := wire.CleanGatewayRoutePrefix(raw)
		return prefix, err == nil
	}
	switch source["CONFIG_CENTER_TYPE"] {
	case "static":
		mount := source["mount"]
		if filepath.Dir(mount) != r.dir {
			return "", false
		}
		dir, err := os.OpenRoot(r.dir)
		if err != nil {
			return "", false
		}
		defer func() { _ = dir.Close() }()
		name := filepath.Base(mount)
		data, err := regularFile(dir, name)
		if err != nil || name != "gateway-"+digest(data)+".yaml" {
			return "", false
		}
		prefix, err := wire.GatewayRoutePrefix(data)
		return prefix, err == nil
	case "etcd":
		m := r.AppliedManifest
		config := m.Gateway.ConfigFrom
		if config.Type != "etcd" || config.Key == "" || config.Key != source["CONFIG_CENTER_ETCD_KEY"] ||
			source["CONFIG_CENTER_ETCD_ENDPOINTS"] != strings.Join(backendURLs(m, config.Backend), ",") {
			return "", false
		}
		backend, err := r.Observer.backend(m, config.Backend)
		if err != nil {
			return "", false
		}
		reader := EndpointBinding{Root: r.root, BackendName: config.Backend, Purpose: gatewayConfigRead, Key: config.Key, Auth: config.Auth, Backend: backend, Runtime: r.Observer}
		reply, err := reader.execute(ctx, wire.Request{Operation: "route-prefix"})
		if err != nil || reply.Revision == 0 || reply.RoutePrefix == nil {
			return "", false
		}
		prefix, err := wire.CleanGatewayRoutePrefix(*reply.RoutePrefix)
		return prefix, err == nil
	}
	return "", false
}

func (report *statusReport) gatewayChecks(m Manifest, lang locale.Language, managedPrefix func(context.Context) (string, bool)) {
	if m.Gateway == nil {
		report.pending.WriteString(lang.Text("gateway forwarding: disabled\n", "网关转发：已关闭\n"))
		return
	}
	g := m.Gateway
	base := g.BaseURL
	if g.Mode == "managed" {
		base = "http://" + g.Listen
	}
	hasRoutes := false
	for _, alias := range keys(m.Services) {
		h := m.Services[alias].HTTP
		if h == nil || h.Route == nil {
			continue
		}
		hasRoutes = true
		report.probe(func(ctx context.Context) (string, error) {
			result := lang.Text("unverified (no read-only probe configured)", "尚未验证（未配置只读探测）")
			if h.Probe != nil && validRouteProbe(h.Route, h.Probe) {
				prefix, known := "", true
				if g.Mode == "managed" {
					prefix, known = managedPrefix(ctx)
				}
				if known {
					probe := *h.Probe
					probe.Path = prefix + probe.Path
					result = gatewayProbe(ctx, base, probe, lang)
				} else {
					result = lang.Text("unverified (gateway route prefix unavailable)", "尚未验证（无法确认网关全局路由前缀）")
				}
			}
			return fmt.Sprintf(lang.Text("%s gateway forwarding %s: %s\n", "%s 网关转发 %s：%s\n"), g.Mode, alias, result), nil
		})
	}
	if !hasRoutes {
		report.pending.WriteString(g.Mode + lang.Text(" gateway forwarding: no service routes\n", " 网关转发：未配置服务路由\n"))
	}
}

func checkExternalRoutes(ctx context.Context, root string, p Plan, r EtcdRuntime) error {
	m := p.Manifest
	g := m.Gateway
	if g == nil || g.Mode != "external" {
		return nil
	}
	source := g.ConfigFrom
	var targets map[string]RouteTarget
	switch {
	case source.Type == "etcd":
		backend, err := r.backend(m, source.Backend)
		if err != nil {
			return err
		}
		var found bool
		targets, found, err = ReadRouteTargets(ctx, EndpointBinding{Root: root, BackendName: source.Backend, Purpose: gatewayConfigRead, Key: source.Key, Backend: backend, Auth: source.Auth, Runtime: r}, g.discoveryType())
		if err != nil {
			return fmt.Errorf("external gateway configuration key %q: %w", source.Key, err)
		}
		if !found {
			return fmt.Errorf("external gateway configuration key %q does not exist", source.Key)
		}
	case source.File != "":
		dir, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		defer func() { _ = dir.Close() }()
		b, err := regularFile(dir, source.File)
		if err != nil {
			return err
		}
		targets, err = (wire.Request{Discovery: g.discoveryType()}).RouteTargets(b)
		if err != nil {
			return fmt.Errorf("external gateway configuration %q: %w", source.File, err)
		}
	}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if h == nil || h.Route == nil {
			continue
		}
		t, found := targets[h.Route.Prefix]
		if !found {
			if g.Discovery == "registry" && g.Pools[s.Name] == "join" {
				return fmt.Errorf("cannot verify route %s targets %s; supply the gateway operator's complete gateway configuration", h.Route.Prefix, s.Name)
			}
			continue
		}
		if t.Service != s.Name || t.StripPrefix != h.Route.StripPrefix {
			return fmt.Errorf("external route %s differs from the declared service or prefix handling", h.Route.Prefix)
		}
	}
	return nil
}
