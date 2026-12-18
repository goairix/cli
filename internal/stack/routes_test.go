package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestInspectAndWriteRoutes(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "users"), "users", "example.com/shop/users", []string{"http", "grpc-server", "health"})
	writeMinimalService(t, filepath.Join(root, "orders"), "orders", "example.com/shop/orders", []string{"http", "grpc-client", "health"})
	writeMinimalGateway(t, filepath.Join(root, "gateway"))

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop",
		Gateway: &Gateway{
			Enabled: true,
			Path:    "./gateway",
			Listen:  "127.0.0.1:8080",
		},
		Services: map[string]Service{
			"users": {
				Path:  "./users",
				Route: &Route{Prefix: "/api/users", StripPrefix: true},
			},
			"orders": {
				Path:        "./orders",
				Route:       &Route{Prefix: "/api/orders", StripPrefix: false},
				GRPCClients: map[string]GRPCTarget{"user": {Target: "users"}},
			},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	rep, err := InspectRoutes(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.HTTPRoutes) != 2 || len(rep.Endpoints) != 2 || len(rep.GRPCEdges) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.GRPCEdges[0].From != "orders" || rep.GRPCEdges[0].Key != "user" || rep.GRPCEdges[0].To != "users" {
		t.Fatalf("unexpected grpc edge: %+v", rep.GRPCEdges[0])
	}

	var buf bytes.Buffer
	if err := WriteRoutes(rep, false, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{"http://127.0.0.1:8080/api/users/*", "http://127.0.0.1:8080/api/orders/*", "orders --[user]--> users"} {
		if !strings.Contains(text, want) {
			t.Errorf("routes output missing %q:\n%s", want, text)
		}
	}

	buf.Reset()
	if err := WriteRoutes(rep, true, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"grpc_edges"`) {
		t.Fatalf("JSON routes missing grpc_edges:\n%s", buf.String())
	}
}

func TestGatewayRoutePrefixSynthesisAndRoutes(t *testing.T) {
	if _, err := NormalizeGatewayRoutePrefix("v1"); err == nil {
		t.Fatal("expected missing leading slash to fail")
	}
	if _, err := NormalizeGatewayRoutePrefix("/v 1"); err == nil {
		t.Fatal("expected whitespace in routePrefix to fail")
	}
	if got, err := NormalizeGatewayRoutePrefix("/v1/"); err != nil || got != "/v1" {
		t.Fatalf("NormalizeGatewayRoutePrefix(/v1/) = %q, %v; want /v1", got, err)
	}

	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "orders"), "orders", "example.com/shop/orders", []string{"http", "health"})
	writeMinimalGateway(t, filepath.Join(root, "gateway"))

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop",
		Gateway: &Gateway{
			Enabled:     true,
			Path:        "./gateway",
			Listen:      "127.0.0.1:8080",
			RoutePrefix: "/v1/",
		},
		Services: map[string]Service{
			"orders": {
				Path:  "./orders",
				Route: &Route{Prefix: "/api/orders", StripPrefix: true},
			},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	// Verify synthesized gateway YAML includes server.route_prefix: /v1.
	plan, err := PreviewPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		t.Fatal(err)
	}
	fullYAML, _, err := SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fullYAML), "route_prefix: /v1") {
		t.Fatalf("synthesized gateway config missing route_prefix: /v1:\n%s", string(fullYAML))
	}

	// Verify InspectRoutes and WriteRoutes reflect gateway_route_prefix and full external URL.
	rep, err := InspectRoutes(root)
	if err != nil {
		t.Fatal(err)
	}
	if rep.GatewayRoutePrefix != "/v1" {
		t.Fatalf("GatewayRoutePrefix = %q, want /v1", rep.GatewayRoutePrefix)
	}
	if len(rep.HTTPRoutes) != 1 || rep.HTTPRoutes[0].GatewayURL != "http://127.0.0.1:8080/v1/api/orders/*" {
		t.Fatalf("unexpected HTTPRoutes: %+v", rep.HTTPRoutes)
	}
	var buf bytes.Buffer
	if err := WriteRoutes(rep, false, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"全局前缀=/v1", "http://127.0.0.1:8080/v1/api/orders/*"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("routes output missing %q:\n%s", want, buf.String())
		}
	}
}
