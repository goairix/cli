package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestParseManifestV2Fixture(t *testing.T) {
	b, err := os.ReadFile("testdata/shop-dev.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(b)
	if err != nil {
		t.Fatalf("ParseManifest(shop-dev.yaml): %v", err)
	}
	if m.SchemaVersion != CurrentSchemaVersion || m.Name != "shop-dev" {
		t.Fatalf("unexpected header: %+v", m)
	}
	if !m.EtcdEnabled() || m.EtcdUIEnabled() {
		t.Fatalf("unexpected etcd flags: enabled=%v ui=%v", m.EtcdEnabled(), m.EtcdUIEnabled())
	}
	if !m.GatewayEnabled() || m.Gateway.EffectiveDiscovery() != "registry" {
		t.Fatalf("unexpected gateway: %+v", m.Gateway)
	}
	order := m.Services["order"]
	if order.Route == nil || order.Route.Prefix != "/api/order" || !order.Route.StripPrefix {
		t.Fatalf("expected shorthand route with stripPrefix=true, got %+v", order.Route)
	}
	if order.GRPCClients["user"].Target != "user" {
		t.Fatalf("unexpected grpc target: %+v", order.GRPCClients)
	}
}

func TestParseManifestRejectsLegacyV1WithMigrationHint(t *testing.T) {
	legacy := []byte(`schemaVersion: 1
name: old-shop
backends:
  shared:
    driver: etcd
    mode: managed
    members: 3
`)
	_, err := ParseManifest(legacy)
	if err == nil {
		t.Fatal("expected error for schemaVersion 1")
	}
	if !strings.Contains(err.Error(), "schemaVersion 2") {
		t.Fatalf("expected migration guidance in EN error, got: %v", err)
	}
	zh := locale.Chinese.Localize(err)
	if !strings.Contains(zh.Error(), "schemaVersion: 2") {
		t.Fatalf("expected migration guidance in ZH error, got: %v", zh)
	}
}

func TestManifestValidation(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "ui without etcd",
			yaml: "schemaVersion: 2\nname: demo\ninfra:\n  etcd:\n    enabled: false\n    ui: true\n",
		},
		{
			name: "uiImages without ui",
			yaml: "schemaVersion: 2\nname: demo\ninfra:\n  etcd:\n    enabled: true\n    ui: false\n    uiImages:\n      backend: example.com/etcd-manager-backend:v1\n",
		},
		{
			name: "uiImages with whitespace",
			yaml: "schemaVersion: 2\nname: demo\ninfra:\n  etcd:\n    enabled: true\n    ui: true\n    uiImages:\n      frontend: \"bad image:v1\"\n",
		},
		{
			name: "registry gateway without etcd",
			yaml: "schemaVersion: 2\nname: demo\ngateway:\n  enabled: true\n  discovery: registry\n",
		},
		{
			name: "gateway configMode etcd without etcd",
			yaml: "schemaVersion: 2\nname: demo\ngateway:\n  enabled: true\n  configMode: etcd\n",
		},
		{
			name: "etcd configMode without etcd",
			yaml: "schemaVersion: 2\nname: demo\nservices:\n  api:\n    path: ./api\n    configMode: etcd\n",
		},
		{
			name: "duplicate explicit port",
			yaml: "schemaVersion: 2\nname: demo\ngateway:\n  enabled: true\n  listen: 127.0.0.1:8080\nservices:\n  api:\n    path: ./api\n    ports:\n      http: 8080\n",
		},
		{
			name: "duplicate route prefix",
			yaml: "schemaVersion: 2\nname: demo\nservices:\n  a:\n    path: ./a\n    route: /api/v1\n  b:\n    path: ./b\n    route: {prefix: /api/v1, stripPrefix: false}\n",
		},
		{
			name: "reserved alias gateway",
			yaml: "schemaVersion: 2\nname: demo\nservices:\n  gateway:\n    path: ./gw\n",
		},
		{
			name: "unknown grpc client target",
			yaml: "schemaVersion: 2\nname: demo\nservices:\n  order:\n    path: ./order\n    grpcClients:\n      user:\n        target: missing\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(tc.yaml)); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestRouteFullObjectForm(t *testing.T) {
	raw := []byte("schemaVersion: 2\nname: demo\nservices:\n  api:\n    path: ./api\n    route:\n      prefix: /v1\n      stripPrefix: false\n")
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := m.Services["api"].Route
	if r == nil || r.Prefix != "/v1" || r.StripPrefix {
		t.Fatalf("unexpected route: %+v", r)
	}
}

func TestManifestGoProxyValidation(t *testing.T) {
	for _, valid := range []string{
		"https://goproxy.cn,direct",
		"https://goproxy.io|https://goproxy.cn,direct",
		"direct",
		"off",
		"file:///tmp/modcache,direct",
	} {
		raw := []byte("schemaVersion: 2\nname: demo\ngoProxy: " + valid + "\n")
		m, err := ParseManifest(raw)
		if err != nil || m.GoProxy != valid {
			t.Fatalf("valid goProxy %q failed: %+v, %v", valid, m, err)
		}
	}
	for _, invalid := range []string{
		"goproxy.cn",
		"ftp://goproxy.cn",
		"https://goproxy.cn,",
		"https://goproxy.cn, direct",
		"https://",
	} {
		raw := []byte("schemaVersion: 2\nname: demo\ngoProxy: \"" + invalid + "\"\n")
		if _, err := ParseManifest(raw); err == nil {
			t.Fatalf("expected error for invalid goProxy %q", invalid)
		}
	}
}

func TestManifestInfraMiddlewaresValidation(t *testing.T) {
	validYAML := `schemaVersion: 2
name: demo
infra:
  postgres:
    enabled: true
    image: postgres:17-alpine
    port: 15432
  mysql:
    enabled: true
    external: true
    host: 10.0.0.10
    port: 3306
  redis:
    enabled: true
    port: 16379
    password: secret
  rabbitmq:
    enabled: true
    port: 15672
    uiPort: 25672
  minio:
    enabled: true
    port: 19000
    uiPort: 19001
services:
  passport:
    path: ./passport
    database: passport_db
`
	m, err := ParseManifest([]byte(validYAML))
	if err != nil {
		t.Fatalf("expected valid infra manifest, got: %v", err)
	}
	if !m.PostgresLocal() || m.MySQLLocal() || !m.MySQLEnabled() || !m.RedisLocal() || !m.RabbitMQLocal() || !m.MinIOLocal() || !m.HasLocalDockerInfra() {
		t.Fatalf("unexpected infra flags: %+v", m.Infra)
	}
	if m.Services["passport"].Database != "passport_db" {
		t.Fatalf("unexpected service database: %+v", m.Services["passport"])
	}

	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"host without external", "schemaVersion: 2\nname: demo\ninfra:\n  postgres:\n    enabled: true\n    host: 10.0.0.1\n"},
		{"whitespace in image", "schemaVersion: 2\nname: demo\ninfra:\n  redis:\n    enabled: true\n    image: \"bad image\"\n"},
		{"duplicate infra port", "schemaVersion: 2\nname: demo\ninfra:\n  postgres:\n    enabled: true\n    port: 5432\n  redis:\n    enabled: true\n    port: 5432\n"},
		{"reserved alias postgres", "schemaVersion: 2\nname: demo\nservices:\n  postgres:\n    path: ./pg\n"},
		{"invalid database name", "schemaVersion: 2\nname: demo\nservices:\n  passport:\n    path: ./passport\n    database: \"bad db;drop\"\n"},
		{"invalid postgres username", "schemaVersion: 2\nname: demo\ninfra:\n  postgres:\n    enabled: true\n    username: \"bad'user\"\n"},
		{"invalid mysql username", "schemaVersion: 2\nname: demo\ninfra:\n  mysql:\n    enabled: true\n    username: \"bad user\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(tc.yaml)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestExampleStackManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "goairix.stack.example.yaml"))
	if err != nil {
		t.Fatalf("read example manifest: %v", err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("docs/goairix.stack.example.yaml failed validation: %v", err)
	}
	if m.Name == "" || len(m.Services) == 0 || m.Infra == nil || m.Gateway == nil {
		t.Fatalf("example manifest missing expected sections: %+v", m)
	}
	if m.EffectiveGoVersion() != "go1.26.11" {
		t.Fatalf("example manifest EffectiveGoVersion = %q, want go1.26.11", m.EffectiveGoVersion())
	}
}

func TestNormalizeGoVersionAndManifestValidation(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"1.26.11", "1.26.11", true},
		{"go1.26.12", "1.26.12", true},
		{"1.27.0", "1.27.0", true},
		{"1.25.8", "", false},
		{"not-a-version", "", false},
	} {
		got, err := NormalizeGoVersion(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("NormalizeGoVersion(%q) = (%q, %v), want (%q, ok=%v)", tc.in, got, err, tc.want, tc.ok)
		}
	}
	if _, err := ParseManifest([]byte("schemaVersion: 2\nname: demo\ngoVersion: 1.25.0\n")); err == nil {
		t.Fatal("expected ParseManifest to reject goVersion < 1.26.11")
	}
	m, err := ParseManifest([]byte("schemaVersion: 2\nname: demo\ngoVersion: go1.26.12\n"))
	if err != nil {
		t.Fatalf("unexpected error for goVersion go1.26.12: %v", err)
	}
	if m.EffectiveGoVersion() != "go1.26.12" {
		t.Fatalf("EffectiveGoVersion = %q, want go1.26.12", m.EffectiveGoVersion())
	}
}
