package stack

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestExternalGatewayDiscovery(t *testing.T) {
	const static = "discovery: {type: static, static: {services: {orders: [{host: upstream, port: 8000}]}}}\n"
	const registry = "discovery: {type: etcd, etcd: {endpoints: [http://etcd:2379], prefix: /http}}\n"
	const routes = "routes: [{prefix: /orders, service: orders}]\n"
	for _, tc := range []struct{ name, discovery, config, field string }{
		{"join with default server", "registry", registry, ""},
		{"static with default server", "static", static, ""},
		{"join with static gateway", "registry", "server: {}\n" + static, "discovery.type"},
		{"static with registry gateway", "static", "server: {}\n" + registry, "discovery.type"},
		{"invalid server", "registry", "server: invalid\n" + registry, "server"},
		{"null server", "registry", "server: null\n" + registry, "server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			g := &Gateway{Mode: "external", Discovery: tc.discovery, ConfigFrom: ConfigFrom{Type: "file", File: "gateway.yaml"}}
			if tc.discovery == "registry" {
				g.Pools = map[string]string{"orders": "join"}
			}
			p := Plan{Manifest: Manifest{Gateway: g}, Services: []ServicePlan{{Name: "orders", Binding: Service{HTTP: &HTTPBinding{Route: &Route{Prefix: "/orders"}}}}}}
			writeTestFile(t, filepath.Join(root, "gateway.yaml"), tc.config+routes)
			err := checkExternalRoutes(t.Context(), root, p, EtcdRuntime{})
			if tc.field == "" && err != nil || tc.field != "" && (err == nil || !strings.Contains(err.Error(), tc.field)) {
				t.Fatalf("expected error field %q, got %v", tc.field, err)
			}
		})
	}
}

func TestExternalGatewayEvidence(t *testing.T) {
	root := t.TempDir()
	gateway := &Gateway{Mode: "external", Discovery: "registry", Pools: map[string]string{"upstream": "join"}, ConfigFrom: ConfigFrom{Type: "file"}}
	h := &HTTPBinding{Route: &Route{Prefix: "/api", StripPrefix: true}}
	srv := Service{HTTP: h}
	p := Plan{Manifest: Manifest{Gateway: gateway, Services: map[string]Service{"alias": srv}}, Services: []ServicePlan{{Alias: "alias", Name: "upstream", Binding: srv}}}
	if err := checkExternalRoutes(t.Context(), root, p, EtcdRuntime{}); err == nil {
		t.Fatal("joined unverifiable target")
	}
	gateway.ConfigFrom.File = "gateway.yaml"
	file := filepath.Join(root, "gateway.yaml")
	if err := os.WriteFile(file, []byte("routes: [{prefix: /api, service: upstream, strip_prefix: true}]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkExternalRoutes(t.Context(), root, p, EtcdRuntime{}); err == nil {
		t.Fatal("accepted routes without a complete external gateway configuration")
	}
	for _, tc := range []struct {
		target string
		ok     bool
	}{{"other", false}, {"upstream", true}} {
		if err := os.WriteFile(file, []byte("server: {}\ndiscovery: {type: etcd, etcd: {endpoints: [http://etcd:2379], prefix: /http/}}\nroutes: [{prefix: /api, service: "+tc.target+", strip_prefix: true}]"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkExternalRoutes(t.Context(), root, p, EtcdRuntime{}); (err == nil) != tc.ok {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/private" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte("instance=upstream"))
	}))
	defer server.Close()
	gateway.BaseURL = server.URL
	h.Probe = &RouteProbe{Path: "/api/check", Contains: "instance=upstream"}
	renderProbes := func(lang locale.Language) string {
		t.Helper()
		var report statusReport
		var out strings.Builder
		report.gatewayChecks(p.Manifest, lang, nil)
		if err := report.write(t.Context(), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := renderProbes(locale.English); !strings.Contains(got, "verified (HTTP 200, expected upstream response)") {
		t.Fatal(got)
	}
	if got := renderProbes(locale.Chinese); !strings.Contains(got, "已验证（HTTP 200，收到预期的上游响应）") {
		t.Fatal(got)
	}
	h.Probe.Path = "/api/private"
	if got := renderProbes(locale.English); !strings.Contains(got, "unverified (HTTP 401)") {
		t.Fatal(got)
	}
	for _, bad := range []string{"https://another.host/api/check", "//another.host/check", "/api/../health", "/health", "/api/%2e%2e/health"} {
		h.Probe.Path = bad
		if validRouteProbe(h.Route, h.Probe) {
			t.Fatal(bad)
		}
	}
}
