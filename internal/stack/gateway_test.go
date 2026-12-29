package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynthesizeGatewayConfigStaticAndRegistry(t *testing.T) {
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop-dev",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Gateway:       &Gateway{Enabled: true, Listen: "127.0.0.1:18080", Discovery: "static"},
	}
	plan := WorkspacePlan{
		Manifest: m,
		Services: []ServicePlan{
			{
				Alias:       "order",
				Name:        "order-svc",
				HTTPEnabled: true,
				Binding:     Service{Route: &Route{Prefix: "/api/order", StripPrefix: true}},
			},
		},
	}
	ports := AllocatedPorts{
		Etcd:     2379,
		Services: map[string]ServicePorts{"order": {HTTP: 18081}},
	}
	full, runtimeYAML, err := SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeDocument(full)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(doc, "server.listen"); got != "127.0.0.1:18080" {
		t.Fatalf("server.listen = %v", got)
	}
	if got := at(doc, "discovery.type"); got != "static" {
		t.Fatalf("discovery.type = %v", got)
	}
	upstreams, _ := at(doc, "discovery.static.services.order-svc").([]any)
	if len(upstreams) != 1 {
		t.Fatalf("expected 1 static upstream, got %v", upstreams)
	}
	u := upstreams[0].(map[string]any)
	if u["host"] != "127.0.0.1" || u["port"] != 18081 {
		t.Fatalf("unexpected static upstream: %v", u)
	}
	// With infra.etcd enabled and configMode omitted, gateway defaults to etcd bootstrap config.
	bootDoc, err := decodeDocument(runtimeYAML)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(bootDoc, "config_center.type"); got != "etcd" {
		t.Fatalf("bootstrap config_center.type = %v, want etcd", got)
	}
	if got := at(bootDoc, "config_center.etcd.key"); got != "/shop-dev/config/gateway.yaml" {
		t.Fatalf("bootstrap config_center.etcd.key = %v", got)
	}

	// Switch to registry mode and verify etcd endpoints and prefix.
	plan.Manifest.Gateway.Discovery = "registry"
	full, _, err = SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	doc, err = decodeDocument(full)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(doc, "discovery.type"); got != "etcd" {
		t.Fatalf("discovery.type = %v, want etcd", got)
	}
	if got := at(doc, "discovery.etcd.prefix"); got != "/shop-dev/http/" {
		t.Fatalf("discovery.etcd.prefix = %v", got)
	}

	// Explicit configMode=local keeps runtimeYAML identical to full config even when etcd is enabled.
	plan.Manifest.Gateway.ConfigMode = "local"
	full, runtimeYAML, err = SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	if string(full) != string(runtimeYAML) {
		t.Fatalf("expected runtimeYAML == full in local mode")
	}
	if strings.Contains(string(full), "\t") || !strings.Contains(string(full), "\n  type: etcd\n") || strings.Contains(string(full), "\n    type: etcd\n") {
		t.Fatalf("expected 2-space YAML indentation (no tabs / no 4-space indent):\n%s", full)
	}
}

func TestMergeGatewayConfigExampleAndSegmentBoundary(t *testing.T) {
	// Standalone invariant: digest must return full 64-hex SHA-256 matching gatewayExampleDigest.
	if got := digest([]byte("gateway-test")); len(got) != 64 {
		t.Fatalf("digest length = %d, want 64 (%q)", len(got), got)
	}
	if !isDefaultGatewayExampleDigest(gatewayExampleDigest) || !isDefaultGatewayExampleDigest(legacyGatewayExampleDigest) {
		t.Fatal("expected both v1.0 and legacy example digests to be recognized")
	}

	bindings := map[string]any{
		"server": map[string]any{"listen": "127.0.0.1:18080"},
		"routes": []any{
			map[string]any{
				"name":         "users-admin",
				"prefix":       "/api/v1/users-admin",
				"strip_prefix": true,
				"service":      "users-admin-svc",
			},
		},
	}

	t.Run("custom gateway.yaml preserves policy and allows sibling segment prefix", func(t *testing.T) {
		customYAML := []byte(`server:
  listen: ":8080"
auth_schemes:
  app_user:
    type: jwt
routes:
  - name: users
    prefix: /api/v1/users
    service: users-svc
`)
		merged, err := mergeGatewayConfig(customYAML, cloneAnyMap(bindings), &Gateway{Enabled: true})
		if err != nil {
			t.Fatalf("expected sibling segment /api/v1/users-admin not to conflict with /api/v1/users: %v", err)
		}
		if _, ok := merged["auth_schemes"]; !ok {
			t.Fatalf("expected custom auth_schemes to be preserved, got %v", merged)
		}
		routes, _ := merged["routes"].([]any)
		if len(routes) != 2 {
			t.Fatalf("expected 2 merged routes, got %d", len(routes))
		}
	})

	t.Run("child path segment under project route still requires explicit declaration", func(t *testing.T) {
		customYAML := []byte(`routes:
  - name: users
    prefix: /api/v1/users
    service: users-svc
`)
		childBindings := map[string]any{
			"server": map[string]any{"listen": "127.0.0.1:18080"},
			"routes": []any{
				map[string]any{
					"name":         "profile",
					"prefix":       "/api/v1/users/profile",
					"strip_prefix": true,
					"service":      "profile-svc",
				},
			},
		}
		if _, err := mergeGatewayConfig(customYAML, childBindings, &Gateway{Enabled: true}); err == nil || !strings.Contains(err.Error(), "declare the route") {
			t.Fatalf("expected explicit child route error, got %v", err)
		}
	})

	t.Run("sibling gateway v1.0 example is replaced by stack bindings", func(t *testing.T) {
		examplePath := filepath.Join("..", "..", "..", "gateway", "gateway.yaml")
		exampleBytes, err := os.ReadFile(examplePath)
		if err != nil {
			t.Skip("standalone checkout; sibling gateway/gateway.yaml not present")
		}
		merged, err := mergeGatewayConfig(exampleBytes, cloneAnyMap(bindings), &Gateway{Enabled: true})
		if err != nil {
			t.Fatalf("mergeGatewayConfig on default v1.0 example failed: %v", err)
		}
		if _, hasExampleAuth := merged["auth_schemes"]; hasExampleAuth {
			t.Fatalf("expected default example gateway.yaml to be replaced by stack bindings, got auth_schemes in %v", merged)
		}
		routes, _ := merged["routes"].([]any)
		if len(routes) != 1 {
			t.Fatalf("expected 1 synthesized stack route, got %d", len(routes))
		}
	})
}

func cloneAnyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func TestWriteInfraComposeOptionalManagerUI(t *testing.T) {
	root := t.TempDir()
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop-dev",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true, UI: false}},
	}
	ports := AllocatedPorts{Etcd: 2379, EtcdUI: 18090}
	path, err := writeInfraCompose(root, m, ports)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "etcd-manager") {
		t.Fatalf("etcd-manager must be omitted when ui=false:\n%s", b)
	}
	if !strings.Contains(string(b), "127.0.0.1:2379:2379") {
		t.Fatalf("expected single-node etcd loopback port:\n%s", b)
	}

	m.Infra.Etcd.UI = true
	path, err = writeInfraCompose(root, m, ports)
	if err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "etcd-manager:") || !strings.Contains(string(b), "127.0.0.1:18090:80") {
		t.Fatalf("expected etcd-manager services when ui=true:\n%s", b)
	}
	if !strings.Contains(string(b), "ETCD_ENDPOINTS: http://etcd:2379") || !strings.Contains(string(b), "/etc/nginx/conf.d/default.conf:ro") {
		t.Fatalf("expected ETCD_ENDPOINTS and nginx.conf mount:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(root, ".goairix", "etcd-manager", "admin-password")); err != nil {
		t.Fatalf("expected generated admin-password: %v", err)
	}
	if !strings.Contains(string(b), managerImage("backend")) || !strings.Contains(string(b), managerImage("frontend")) {
		t.Fatalf("expected default official-built manager images:\n%s", b)
	}

	// Custom images override only specified roles; omitted roles still fall back to official source build.
	m.Infra.Etcd.UIImages = &EtcdUIImages{
		Backend: "ghcr.io/example/etcd-manager-backend:v0.2.0",
	}
	path, err = writeInfraCompose(root, m, ports)
	if err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ghcr.io/example/etcd-manager-backend:v0.2.0") || !strings.Contains(string(b), managerImage("frontend")) {
		t.Fatalf("expected custom backend + official fallback frontend:\n%s", b)
	}

	m.Infra.Etcd.UIImages.Frontend = "ghcr.io/example/etcd-manager-frontend:v0.2.0"
	path, err = writeInfraCompose(root, m, ports)
	if err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ghcr.io/example/etcd-manager-backend:v0.2.0") || !strings.Contains(string(b), "ghcr.io/example/etcd-manager-frontend:v0.2.0") {
		t.Fatalf("expected both custom manager images:\n%s", b)
	}
	if _, custom := resolvedManagerImage(m, "backend"); !custom {
		t.Fatal("expected custom=true for configured backend image")
	}
	if _, custom := resolvedManagerImage(m, "frontend"); !custom {
		t.Fatal("expected custom=true for configured frontend image")
	}
}
