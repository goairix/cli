package stack

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestStackSeedBoundaries(t *testing.T) {
	if wire.Marker("one/", "two") == wire.Marker("one", "/two") {
		t.Fatal("ambiguous seed marker")
	}
	for _, doc := range []string{"[]", "null", "a: b\n---\nc: d", "bad: 1\nbad: 2"} {
		if (wire.Request{ConfigKind: "service", Document: []byte("app: {name: order}")}).CheckConfig([]byte(doc)) == nil {
			t.Fatalf("invalid seed %q", doc)
		}
	}
	if !compatibleHelper(legacySeedHelper) || !compatibleHelper(legacyRouteHelper) || !compatibleHelper(legacyDiscoveryHelper) || !compatibleHelper(legacyV081Helper) || compatibleHelper("unknown") {
		t.Fatal("only a known helper lock may be upgraded")
	}
}

func TestStackExternalEtcdHelperBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("standalone cross-build")
	}
	dir := t.TempDir()
	if err := extractEtcdHelper(dir); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		cmd := exec.Command("go", "build", "-mod=readonly", "-o", filepath.Join(t.TempDir(), "probe"), ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", arch, err, out)
		}
	}
	// Ensure helper and host select identical versions of all shared modules.
	mods := func(dir string) map[string]string {
		cmd := exec.Command("go", "list", "-mod=readonly", "-deps", "-f", "{{with .Module}}{{.Path}} {{.Version}}{{end}}", ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("module graph: %v %s", err, out)
		}
		m := map[string]string{}
		for _, line := range bytes.Split(out, []byte("\n")) {
			fields := bytes.Fields(line)
			if len(fields) == 2 {
				m[string(fields[0])] = string(fields[1])
			}
		}
		return m
	}
	host := mods("./helper")
	for pkg, ver := range mods(dir) {
		if host[pkg] != ver {
			t.Errorf("%s: host %s, helper %s", pkg, host[pkg], ver)
		}
	}
}

func TestStackRouteTargets(t *testing.T) {
	doc := []byte("server: {}\ndiscovery: {type: static, static: {services: []}}\nauth_schemes: {jwt: {secret: private}}\nroutes:\n  - {prefix: /api, service: orders, strip_prefix: true, metadata: {sensitive: private}}")
	req := wire.Request{Discovery: "static"}
	routes, err := req.RouteTargets(doc)
	if err != nil || len(routes) != 1 || routes["/api"].Service != "orders" || !routes["/api"].StripPrefix {
		t.Fatalf("invalid projection: %v %v", routes, err)
	}
	for _, invalid := range []string{"", "routes: []", "routes: [secret-value]", "routes: []\n---\n{}", "routes: [{prefix: /api, service: orders}, {prefix: /api, service: other}]"} {
		if _, err := req.RouteTargets([]byte(invalid)); err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Fatal("unredacted or missing route validation error")
		}
	}
}

func TestChineseDiffSummary(t *testing.T) {
	for input, want := range map[string]string{
		"identical bytes":                  "内容相同",
		"document changed (9 -> 43 bytes)": "文档已更改（9 → 43 字节）",
		"2 top-level fields added, 3 changed, 4 removed (9 -> 43 bytes)": "顶层字段新增 2 个、修改 3 个、移除 4 个（9 → 43 字节）",
		"unexpected secret": "无法解析变更摘要",
	} {
		if got := diffSummary(locale.Chinese, input); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestServiceConfigMatchesProject(t *testing.T) {
	req := wire.Request{ConfigKind: "service", Key: "/config/example", Document: []byte("app: {name: example}\nhello: {limit: 4, names: []}\n")}
	const prefix = "app: {name: example}\n"
	for _, tc := range []struct{ body, field string }{
		{prefix + "hello: {limit: 7, names: [a, b]}\nextra: true", ""},
		{prefix, "hello"},
		{prefix + "hello: {names: []}", ""},
		{"APP: {NAME: example}\nHELLO: {}", ""},
		{prefix + "hello: {}\nHELLO: {limit: 3}", "ambiguous"},
		{prefix + "hello: {limit: 3, names: private-value}", "hello.names"},
		{prefix + "hello: {limit: {secret: private-value}, names: []}", "hello.limit"},
		{string(req.Document) + "---\nprivate-value", "one YAML mapping"},
	} {
		err := req.CheckConfig([]byte(tc.body))
		if tc.field == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.field) || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("expected redacted error for %q: %v", tc.field, err)
		}
	}
}

func TestManagedGatewayChecksOnlyStackBindings(t *testing.T) {
	req := wire.Request{ConfigKind: "gateway", Key: "/gateway", GatewayBindings: []wire.GatewayBinding{{
		RouteTarget: wire.RouteTarget{Prefix: "/orders", Service: "orders", StripPrefix: true}, Host: "api", Port: 9000,
	}}}
	const doc = "server: {route_prefix: /v1}\ndiscovery: {type: static, static: {services: {orders: [{host: api, port: 9000}], other: []}}}\nroutes:\n- {prefix: /orders, service: orders, strip_prefix: true, middleware: {auth: {mode: required}}}\n- {prefix: /manual, service: other}"
	if err := req.CheckConfig([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, new, field string }{
		{"server: {route_prefix: /v1}\n", "", "server"},
		{"/orders", "/other", "/orders"},
		{"service: orders", "service: other", "/orders"},
		{"strip_prefix: true", "strip_prefix: false", "/orders"},
		{"host: api", "host: other", "discovery.static.services.orders"},
		{"port: 9000", "port: 9001", "discovery.static.services.orders"},
		{"port: 9000}", "port: 9000}, {host: api, port: 8999}", "discovery.static.services.orders"},
	} {
		if err := req.CheckConfig([]byte(strings.Replace(doc, tc.old, tc.new, 1))); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("%s: %v", tc.new, err)
		}
	}
	if err := req.CheckConfig([]byte(strings.Replace(doc, "port: 9000", "PORT: '9000'", 1))); err != nil {
		t.Fatal(err)
	}
	req.GatewayBindings[0].Host = ""
	req.Discovery = "etcd"
	reg := strings.Replace(doc, "type: static, static: {services: {orders: [{host: api, port: 9000}], other: []}}", "type: etcd", 1)
	if err := req.CheckConfig([]byte(reg)); err == nil {
		t.Fatal("accepted missing registry configuration")
	}
	if err := req.CheckConfig([]byte(strings.Replace(reg, "type: etcd", "type: etcd, etcd: {endpoints: [http://etcd:2379], prefix: /http}", 1))); err != nil {
		t.Fatal(err)
	}
}

func TestStackConfigGetAndDiff(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' '{"Revision":7,"Document":"YXBwOgogIG5hbWU6IGNhdGFsb2cKaGVsbG86CiAgbWF4X25hbWVfcnVuZXM6IDMyCg==","Diff":"1 top-level fields added, 0 changed, 0 removed (44 -> 60 bytes)","Endpoints":[{"URL":"http://etcd-shared-1:2379","ClusterID":"1234","Key":"/shop/config/catalog","Found":true}]}'
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	m := Manifest{
		SchemaVersion: 1,
		Name:          "shop",
		Backends:      map[string]Backend{"shared": {Driver: "etcd", Mode: "managed", Members: 1}},
		ConfigCenter:  &ConfigCenter{Backend: "shared", KeyPrefix: "/shop/config"},
		Services:      map[string]Service{"catalog": {Path: "catalog", ConfigKey: "/shop/config/catalog"}},
	}
	rt := EtcdRuntime{
		Network:     "goairix-shop-net",
		HelperImage: "helper",
		Backends:    map[string]Backend{"shared": {Driver: "etcd", Mode: "managed", ClusterID: "1234", Endpoints: []string{"http://etcd-shared-1:2379"}}},
	}

	var stdout bytes.Buffer
	if err := getStackConfig(t.Context(), root, "catalog", "", false, m, rt, &stdout); err != nil {
		t.Fatalf("getStackConfig stdout: %v", err)
	}
	wantDoc := "app:\n  name: catalog\nhello:\n  max_name_runes: 32\n"
	if stdout.String() != wantDoc {
		t.Fatalf("got %q, want %q", stdout.String(), wantDoc)
	}

	outFile := filepath.Join(root, "catalog.yaml")
	if err := getStackConfig(t.Context(), root, "catalog", "catalog.yaml", false, m, rt, &stdout); err != nil {
		t.Fatalf("getStackConfig --out: %v", err)
	}
	gotBytes, err := os.ReadFile(outFile)
	if err != nil || string(gotBytes) != wantDoc {
		t.Fatalf("written file = %q, err = %v", gotBytes, err)
	}
	if err := getStackConfig(t.Context(), root, "catalog", "catalog.yaml", false, m, rt, &stdout); err == nil {
		t.Fatal("expected refusal to overwrite existing file without --force")
	}
	if err := getStackConfig(t.Context(), root, "catalog", "catalog.yaml", true, m, rt, &stdout); err != nil {
		t.Fatalf("getStackConfig --force: %v", err)
	}

	var diffOut bytes.Buffer
	target := (&ServicePlan{
		Alias:   "catalog",
		Config:  []byte(wantDoc),
		Binding: m.Services["catalog"],
	}).remoteConfig(m.ConfigCenter)
	if err := target.diffFile(t.Context(), root, "catalog", outFile, m, rt, locale.Chinese, &diffOut); err != nil {
		t.Fatalf("diffFile: %v", err)
	}
	if !strings.Contains(diffOut.String(), "远端修订号 7") || !strings.Contains(diffOut.String(), "顶层字段新增 1 个") {
		t.Fatalf("unexpected diff output: %q", diffOut.String())
	}
}
