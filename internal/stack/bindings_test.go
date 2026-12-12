package stack

import (
	"path/filepath"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestResolvePortsAndSynthesizeServiceConfig(t *testing.T) {
	root := t.TempDir()
	orderDir := filepath.Join(root, "order")
	userDir := filepath.Join(root, "user")

	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	writeFixture := func(dir, name, mod string, comps []string) {
		t.Helper()
		p, err := scaffold.NewProject(pack, name, mod, comps)
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
			writeTestFile(t, filepath.Join(dir, f), string(files[f].Data))
		}
	}
	writeFixture(orderDir, "order", "example.com/shop/order", []string{"http", "grpc-client", "config-center"})
	writeFixture(userDir, "user", "example.com/shop/user", []string{"grpc-server", "health"})
	writeTestFile(t, filepath.Join(root, "local", "order.override.yaml"), "hello:\n  max_name_runes: 128\n")
	writeTestFile(t, filepath.Join(root, "local", "order.env"), "# comment\nFOO=bar\nexport QUOTED=\"hello world\"\n")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop-dev",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Gateway:       &Gateway{Enabled: true, Listen: "127.0.0.1:18080", Discovery: "static"},
		Services: map[string]Service{
			"order": {
				Path:         "order",
				Route:        &Route{Prefix: "/api/order", StripPrefix: true},
				ConfigMode:   "etcd",
				EnvFile:      "local/order.env",
				OverrideFile: "local/order.override.yaml",
				GRPCClients:  map[string]GRPCTarget{"user": {Target: "user"}},
			},
			"user": {
				Path:  "user",
				Ports: &ServicePorts{GRPC: 13123},
			},
		},
	}
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: shop-dev\n")

	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports1, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		t.Fatal(err)
	}
	if ports1.Services["user"].GRPC != 13123 {
		t.Fatalf("expected explicit grpc port 13123, got %d", ports1.Services["user"].GRPC)
	}
	if ports1.Services["order"].HTTP == 0 || ports1.Services["order"].HTTP == 18080 {
		t.Fatalf("unexpected auto HTTP port: %d", ports1.Services["order"].HTTP)
	}
	// Second resolution must reuse persisted ports.
	ports2, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		t.Fatal(err)
	}
	if ports2.Services["order"].HTTP != ports1.Services["order"].HTTP || ports2.Etcd != ports1.Etcd {
		t.Fatalf("ports changed across resolves: %+v vs %+v", ports1, ports2)
	}

	var orderPlan ServicePlan
	for _, s := range plan.Services {
		if s.Alias == "order" {
			orderPlan = s
		}
	}
	fullYAML, _, err := SynthesizeServiceConfig(root, plan, orderPlan, ports1)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeDocument(fullYAML)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(doc, "server.http.host"); got != "127.0.0.1" {
		t.Fatalf("server.http.host = %v, want 127.0.0.1", got)
	}
	if got := at(doc, "server.http.port"); got != ports1.Services["order"].HTTP {
		t.Fatalf("server.http.port = %v, want %d", got, ports1.Services["order"].HTTP)
	}
	if got := at(doc, "hello.max_name_runes"); got != 128 {
		t.Fatalf("overrideFile not applied: hello.max_name_runes = %v", got)
	}
	if got := at(doc, "grpc_client.targets.user.endpoint"); got != "127.0.0.1:13123" {
		t.Fatalf("grpc target endpoint = %v, want 127.0.0.1:13123", got)
	}
	if got := at(doc, "config_center.type"); got != "etcd" {
		t.Fatalf("config_center.type = %v, want etcd", got)
	}
	if got := at(doc, "config_center.etcd.key"); got != "/shop-dev/config/order" {
		t.Fatalf("config_center.etcd.key = %v, want /shop-dev/config/order", got)
	}

	env, err := ParseEnvFile(filepath.Join(root, "local", "order.env"))
	if err != nil {
		t.Fatal(err)
	}
	if env["FOO"] != "bar" || env["QUOTED"] != "hello world" {
		t.Fatalf("unexpected parsed env: %v", env)
	}
}
