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
