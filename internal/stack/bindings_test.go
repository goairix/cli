package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestStackBindings(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	serviceFixture(t, filepath.Join(base, "order"), "orders", "example.com/orders")
	m := Manifest{SchemaVersion: 1, Name: "dev", Services: map[string]Service{"order": {Path: "../order"}}}
	p, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	s := p.Services[0]
	if s.Name != "orders" || !s.HTTPEnabled || s.Environment["SERVER_HTTP_HOST"] != "0.0.0.0" || !strings.Contains(string(s.Config), "max_name_runes") {
		t.Fatalf("bad resolved service: %s", s.Config)
	}
	m.Services["order"] = Service{Path: "../order", GRPC: &GRPCBinding{Register: true}}
	m.Backends = map[string]Backend{"db": {Driver: "etcd", Mode: "managed", Members: 1}}
	m.Registry = &Registry{GRPC: &RegistryBinding{Backend: "db", Prefix: "/grpc"}}
	if _, err := BuildPlan(root, m); err == nil {
		t.Fatal("accepted gRPC registration without component")
	}
}

func TestStackBindingRoles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "deployment")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(root), "service")
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := scaffold.NewProject(pack, "order", "example.com/order", []string{"http", "grpc-server", "grpc-client", "registry", "gateway", "config-center"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"go.mod", "api/go.mod", ".goairix.yaml"} {
		writeTestFile(t, filepath.Join(path, k), string(files[k].Data))
	}
	writeTestFile(t, filepath.Join(path, "configs", "config.yaml"), "app: {name: actual-order}\nhello: {max_name_runes: 3}\nserver: {http: {enabled: true, port: 8000}, grpc: {enabled: true, port: 9000}}\ngrpc_client: {targets: {user: {mode: fixed, address: old:9000}}}\n")
	dev := Manifest{SchemaVersion: 1, Name: "dev", Backends: map[string]Backend{"data": {Mode: "managed", Driver: "etcd", Members: 3}}, Registry: &Registry{GRPC: &RegistryBinding{Backend: "data", Prefix: "/grpc"}}, Services: map[string]Service{"order": {Path: "../service", GRPCClients: map[string]GRPCTarget{"user": {Mode: "discovery", ServiceName: "example-user.HelloService"}}}}}
	p, err := BuildPlan(root, dev)
	if err != nil {
		t.Fatal(err)
	}
	s := p.Services[0]
	if s.Name != "actual-order" || s.Environment["GATEWAY_ENABLED"] != "false" || s.Environment["GRPC_ETCD_ENABLED"] != "false" || s.Environment["GRPC_ETCD_ADDR"] != "http://etcd-data-1:2379,http://etcd-data-2:2379,http://etcd-data-3:2379" || s.Environment["GRPC_CLIENT_TARGETS_USER_MODE"] != "discovery" || s.Environment["SERVER_GRPC_PORT"] != "9000" {
		t.Fatalf("incorrect runtime bindings: %v", s.Environment)
	}
	svc := dev.Services["order"]
	svc.GRPC = &GRPCBinding{Register: true}
	svc.GRPCClients["user"] = GRPCTarget{Mode: "fixed", Address: "user:9000"}
	dev.Services["order"] = svc
	p, err = BuildPlan(root, dev)
	if err != nil {
		t.Fatal(err)
	}
	if p.Services[0].Environment["GRPC_ETCD_ENABLED"] != "true" || p.Services[0].Environment["GRPC_CLIENT_TARGETS_USER_ADDRESS"] != "user:9000" {
		t.Fatal(p.String())
	}
	// The same project with a config key boots from Compose and publishes the bound document.
	if s.Bootstrap != nil || !strings.Contains(string(s.mountedConfig()), "max_name_runes") {
		t.Fatal("static service lost its local configuration")
	}
	dev.ConfigCenter = &ConfigCenter{Backend: "data", KeyPrefix: "/config/"}
	svc.ConfigKey, svc.SeedFile = "/config/order", "order-seed.yaml"
	dev.Services["order"] = svc
	writeTestFile(t, filepath.Join(root, svc.SeedFile), "hello: {max_name_runes: 9}\nconfig_center: {etcd: {timeout: 6s, password: obsolete}}\n")
	p, err = BuildPlan(root, dev)
	if err != nil {
		t.Fatal(err)
	}
	s = p.Services[0]
	remote, err := decodeDocument(s.Config)
	if err != nil || at(remote, "app.name") != "actual-order" || at(remote, "hello.max_name_runes") != 9 ||
		at(remote, "server.http.host") != "0.0.0.0" || at(remote, "grpc_client.targets.user.address") != "user:9000" || remote["config_center"] != nil {
		t.Fatal("incomplete effective remote configuration")
	}
	body, err := renderBusiness(root, t.TempDir(), strings.Repeat("a", 32), imageLock{}, s, dev.Services)
	if err != nil {
		t.Fatal(err)
	}
	env := body["environment"].(map[string]string)
	if env["CONFIG_CENTER_TYPE"] != "etcd" || env["CONFIG_CENTER_ETCD_KEY"] != svc.ConfigKey ||
		env["CONFIG_CENTER_ETCD_ENDPOINTS"] != "http://etcd-data-1:2379,http://etcd-data-2:2379,http://etcd-data-3:2379" {
		t.Fatal("missing Compose config center environment")
	}
	volumes := body["volumes"].([]string)
	if env["GOAIRIX_CONFIG_STATUS_FILE"] != "/run/goairix-status/config.json" || !strings.HasSuffix(volumes[len(volumes)-1], "/status-order:/run/goairix-status") {
		t.Fatal("missing process configuration status mount")
	}
	mount := strings.TrimSuffix(body["volumes"].([]string)[0], ":/run/goairix/config.yaml:ro")
	bootstrap, err := os.ReadFile(mount)
	if err != nil || strings.Contains(string(bootstrap), "obsolete") {
		t.Fatal("invalid local bootstrap")
	}
	local, err := decodeDocument(bootstrap)
	if err != nil || len(local) != 1 || at(local, "config_center.etcd.timeout") != "6s" {
		t.Fatal("business configuration mounted locally")
	}
	svc.EnvFile = "local.env"
	dev.Services["order"] = svc
	writeTestFile(t, filepath.Join(root, "local.env"), "APP_NAME=other-secret-value\n")
	_, err = BuildPlan(root, dev)
	if err == nil || !strings.Contains(err.Error(), "local.env") || strings.Contains(err.Error(), "other-secret-value") {
		t.Fatalf("expected redacted environment conflict: %v", err)
	}
}

func TestPinViperSubsectionEnvironment(t *testing.T) {
	env := map[string]string{"SERVER_HTTP_HOST": "10.1.0.1", "SERVER_GRPC_HOST": "10.2.0.1", "GRPC_CLIENT_TARGETS_USER_ADDRESS": "user:9000", "GRPC_ETCD_PREFIX": "/dev/grpc", "GATEWAY_ETCD_PASSWORD": "${MY_PASSWORD:?}", "APP_NAME": "orders"}
	p := ServicePlan{Environment: env, SecretRefs: map[string]string{"GATEWAY_ETCD_PASSWORD": "MY_PASSWORD"}}
	p.pinSectionEnvironment()
	if p.SecretRefs["GATEWAY_GATEWAY_ETCD_PASSWORD"] != "MY_PASSWORD" {
		t.Fatal("subsection credential reference missing")
	}
	for name, value := range map[string]string{"SERVER_SERVER_HTTP_HOST": "10.1.0.1", "SERVER_SERVER_GRPC_HOST": "10.2.0.1", "GRPC_CLIENT_GRPC_CLIENT_TARGETS_USER_ADDRESS": "user:9000", "ETCD_ETCD_GRPC_KEY_PREFIX": "/dev/grpc", "GATEWAY_GATEWAY_ETCD_PASSWORD": "${MY_PASSWORD:?}", "APP_APP_NAME": "orders"} {
		if env[name] != value {
			t.Errorf("%s not pinned", name)
		}
	}
}
