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
	if err != nil || strings.Contains(string(cfg), "prefix: /api") || !strings.Contains(string(cfg), "key: /routes") {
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
