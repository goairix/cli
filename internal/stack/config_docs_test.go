package stack

import (
	"bytes"
	"context"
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
		if validateConfigDocument([]byte(doc)) == nil {
			t.Fatalf("invalid seed %q", doc)
		}
	}
	m := Manifest{ConfigCenter: &ConfigCenter{Backend: "external", KeyPrefix: "/config"}, Backends: map[string]Backend{"external": {Mode: "external"}}, Services: map[string]Service{"orders": {ConfigKey: "/config/order", SeedFile: "missing"}}}
	if err := SeedStackDocuments(context.Background(), t.TempDir(), m, EtcdRuntime{}, nil); err != nil {
		t.Fatal(err)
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
	doc := []byte("auth_schemes: {jwt: {secret: private}}\nroutes:\n  - {prefix: /api, service: orders, strip_prefix: true, metadata: {sensitive: private}}")
	routes, err := wire.RouteTargets(doc)
	if err != nil || len(routes) != 1 || routes["/api"].Service != "orders" || !routes["/api"].StripPrefix {
		t.Fatalf("invalid projection: %v %v", routes, err)
	}
	for _, invalid := range []string{"", "routes: [secret-value]", "routes: []\n---\n{}", "routes: [{prefix: /api, service: orders}, {prefix: /api, service: other}]"} {
		if _, err := wire.RouteTargets([]byte(invalid)); err == nil || strings.Contains(err.Error(), "secret-value") {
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
