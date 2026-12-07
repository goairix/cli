package stack

import (
	"strings"
	"testing"
)

func TestStackGatewayModes(t *testing.T) {
	p := Plan{Manifest: Manifest{Gateway: &Gateway{Mode: "managed", Listen: "127.0.0.1:8080", Discovery: "static", RoutesFrom: RoutesFrom{Type: "file"}}}, Services: []ServicePlan{{Alias: "order", Name: "actual", HTTPPort: 9000, Binding: Service{HTTP: &HTTPBinding{Route: &Route{Prefix: "/api", StripPrefix: true}}}}}}
	doc, err := gatewayRoutes(p)
	if err != nil || !strings.Contains(string(doc), "service: actual") || !strings.Contains(string(doc), "strip_prefix: true") {
		t.Fatalf("%s %v", doc, err)
	}
	cfg, _, err := gatewayBootstrap(t.TempDir(), p)
	if err != nil || !strings.Contains(string(cfg), "host: order") || !strings.Contains(string(cfg), "prefix: /api") {
		t.Fatalf("%s %v", cfg, err)
	}
	p.Manifest.Backends = map[string]Backend{"shared": {Mode: "managed", Members: 1}}
	p.Manifest.Gateway.RoutesFrom = RoutesFrom{Type: "etcd", Backend: "shared", Key: "/routes"}
	cfg, _, err = gatewayBootstrap(t.TempDir(), p)
	if err != nil || !strings.Contains(string(cfg), "prefix: /api") || strings.Contains(string(cfg), "config_center:") {
		t.Fatalf("%s %v", cfg, err)
	}
}

func TestGatewayKeepsVerifiedDiscoveryWhenLoadingRemoteRoutes(t *testing.T) {
	p := Plan{Manifest: Manifest{Gateway: &Gateway{Mode: "managed", Discovery: "registry", RoutesFrom: RoutesFrom{Type: "etcd", Backend: "config", Key: "/routes"}}, Backends: map[string]Backend{"config": {Mode: "managed", Members: 1}, "registry": {Mode: "external", Endpoints: []string{"https://registry.internal:2379"}}}, Registry: &Registry{HTTP: &RegistryBinding{Backend: "registry", Prefix: "/assigned", ReadAuth: Auth{UsernameEnv: "READER", PasswordEnv: "PASSWORD"}}}}}
	_, mount, err := gatewayBootstrap(t.TempDir(), p)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"CONFIG_CENTER_TYPE": "etcd", "CONFIG_CENTER_ETCD_KEY": "/routes", "CONFIG_CENTER_ETCD_ENDPOINTS": "http://etcd-config-1:2379", "GATEWAY_DISCOVERY_TYPE": "etcd", "GATEWAY_DISCOVERY_ETCD_PREFIX": "/assigned", "GATEWAY_DISCOVERY_ETCD_ENDPOINTS": "https://registry.internal:2379", "GATEWAY_DISCOVERY_ETCD_PASSWORD": "${PASSWORD:?}"} {
		if mount.Environment[k] != v {
			t.Errorf("%s = %q", k, mount.Environment[k])
		}
	}
}

func TestGatewayPolicyMerge(t *testing.T) {
	const project = "server: {route_prefix: /v1, read_timeout: 12s}\ntelemetry: {enabled: true}\nauth_schemes: {team: {type: jwt}}\nroutes:\n- {name: protected, prefix: /catalog, strip_prefix: true, service: actual, middleware: {auth: {mode: required, scheme: team}}}\n- {name: custom, prefix: /custom, service: legacy}\ndiscovery: {static: {services: {legacy: [{host: legacy.internal, port: 89}]}}}\n"
	p := Plan{Manifest: Manifest{Gateway: &Gateway{Mode: "managed", Repo: "custom", RoutesFrom: RoutesFrom{Type: "file"}, Discovery: "static"}}, gateway: &ServicePlan{Config: []byte(project)}, Services: []ServicePlan{{Alias: "catalog", Name: "actual", HTTPPort: 8010, Binding: Service{HTTP: &HTTPBinding{Route: &Route{Prefix: "/catalog", StripPrefix: true}}}}}}
	b, _, err := gatewayBootstrap(t.TempDir(), p)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"required", "team", "legacy.internal", "12s", "enabled: true", "8010", "/custom"} {
		if !strings.Contains(string(b), value) {
			t.Fatalf("missing %q: %s", value, b)
		}
	}
	if strings.Count(string(b), "prefix: /catalog") != 1 || strings.Contains(string(b), "mode: none") {
		t.Fatal(string(b))
	}
	p.Manifest.Gateway.RoutesFrom = RoutesFrom{Type: "etcd", Backend: "shared", Key: "/cfg/gateway.yaml"}
	p.Manifest.Backends = map[string]Backend{"shared": {Mode: "managed", Members: 1}}
	remote, mount, err := gatewayBootstrap(t.TempDir(), p)
	if err != nil || string(b) != string(remote) || !strings.Contains(string(remote), "route_prefix: /v1") ||
		strings.TrimSpace(string(mount.mountedConfig())) != "{}" || mount.Environment["CONFIG_CENTER_ETCD_KEY"] != "/cfg/gateway.yaml" {
		t.Fatalf("remote gateway policy or bootstrap differs: %v", err)
	}
	for _, bad := range []string{strings.Replace(project, "service: actual", "service: other", 1), strings.Replace(project, "strip_prefix: true", "strip_prefix: false", 1), strings.Replace(project, "name: custom", "name: catalog", 1)} {
		p.gateway.Config = []byte(bad)
		if _, _, err := gatewayBootstrap(t.TempDir(), p); err == nil {
			t.Error("accepted route conflict")
		}
	}
}

func TestGatewayKeepsCaseInsensitiveRoutePolicy(t *testing.T) {
	source := []byte("Routes:\n- Name: catalog\n  Prefix: /catalog\n  Service: actual\n  Middleware: {auth: {mode: required}}\n")
	p := Plan{Manifest: Manifest{Gateway: &Gateway{Mode: "managed", Discovery: "static", RoutesFrom: RoutesFrom{Type: "file"}}}, gateway: &ServicePlan{Config: source}, Services: []ServicePlan{{Alias: "catalog", Name: "actual", Binding: Service{HTTP: &HTTPBinding{Route: &Route{Prefix: "/catalog"}}}}}}
	data, _, err := gatewayBootstrap(t.TempDir(), p)
	if err != nil || strings.Contains(string(data), "mode: none") || strings.Count(string(data), "/catalog") != 1 || !strings.Contains(string(data), "required") {
		t.Fatalf("%s %v", data, err)
	}
}

func TestProjectMustDeclareShadowingChildRoute(t *testing.T) {
	const parent = "- {name: team, prefix: /team, service: team, middleware: {auth: {mode: required}}}\n"
	const child = "- {name: reports, prefix: /team/reports, service: reports, middleware: {auth: {mode: required}}}\n"
	plan := Plan{
		Manifest: Manifest{Gateway: &Gateway{Mode: "managed", Discovery: "static", RoutesFrom: RoutesFrom{Type: "file"}}},
		gateway:  &ServicePlan{},
		Services: []ServicePlan{{Alias: "reports", Name: "reports", Binding: Service{HTTP: &HTTPBinding{Route: &Route{Prefix: "/team/reports"}}}}},
	}
	for _, tc := range []struct {
		routes string
		accept bool
	}{
		{parent, false}, {parent + child, true}, {child + parent, true},
	} {
		plan.gateway.Config = []byte("routes:\n" + tc.routes)
		data, _, err := gatewayBootstrap(t.TempDir(), plan)
		if tc.accept && (err != nil || strings.Contains(string(data), "mode: none")) {
			t.Fatalf("explicit child policy lost: %v", err)
		}
		if !tc.accept && (err == nil || !strings.Contains(err.Error(), "/team/reports")) {
			t.Fatalf("expected actionable overlap error, got %v", err)
		}
	}
}
