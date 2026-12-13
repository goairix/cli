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
