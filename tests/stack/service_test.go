package stack_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestStackServiceNew(t *testing.T) {
	base := t.TempDir()
	binary := filepath.Join(base, "goairix")
	run := func(dir, cmd string, args ...string) string {
		t.Helper()
		c := exec.CommandContext(t.Context(), cmd, args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GOWORK=off")
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", cmd, args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	run("../..", "go", "build", "-o", binary, "./cmd/goairix")
	run(base, binary, "stack", "init", "demo")
	root := filepath.Join(base, "demo")
	dest := filepath.Join(base, "shop API")
	// new and add should resolve the same bindings for the actual generated checkout.
	const manifest = `schemaVersion: 1
name: demo
goModulePrefix: example.com/shop/
backends: {main: {mode: managed, driver: etcd, members: 1}}
configCenter: {backend: main, keyPrefix: /demo/config}
registry:
  grpc: {backend: main, prefix: /demo/grpc}
  http: {backend: main, prefix: /demo/http}
gateway: {mode: managed, listen: '127.0.0.1:8080', discovery: registry, routesFrom: {type: file}}
`
	writeManifest := func(dir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, stack.ManifestFile), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(root)
	run(root, binary, "stack", "service", "new", "inventory",
		"--components", "gateway,config-center,grpc-server,registry", "--dir", dest)
	for _, dir := range []string{root, dest} {
		if _, err := os.Stat(filepath.Join(dir, scaffold.SkillPath)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := stack.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	got := m.Services["inventory"]
	if got.Path != "../shop API" || got.ConfigKey != "/demo/config/inventory" || got.HTTP == nil || got.HTTP.Route == nil ||
		got.HTTP.Route.Prefix != "/api/inventory" || got.GRPC == nil || !got.GRPC.Register {
		t.Fatalf("generated bindings: %+v", got)
	}
	other := filepath.Join(base, "second-stack")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	writeManifest(other)
	if err := os.Remove(filepath.Join(dest, scaffold.SkillPath)); err != nil {
		t.Fatal(err)
	}
	run(other, binary, "stack", "service", "add", dest)
	if _, err := os.Stat(filepath.Join(dest, scaffold.SkillPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("service add changed an existing checkout: %v", err)
	}
	attached, err := stack.Load(other)
	if err != nil || !reflect.DeepEqual(got, attached.Services["inventory"]) {
		t.Fatalf("add and new disagree: %+v vs %+v (%v)", got, attached.Services["inventory"], err)
	}

	service, err := os.OpenRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	p, err := scaffold.ReadProject(service)
	if err != nil {
		t.Fatal(err)
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil || p.Template != pack.Lock || p.Name != "inventory" || p.Module != "example.com/shop/inventory" {
		t.Fatalf("project/template %v %v", p, err)
	}
	if got := run(dest, "git", "config", "--local", "core.hooksPath"); got != "scripts/hooks" {
		t.Fatal(got)
	}
	for _, f := range []string{"scripts/hooks/pre-commit", "scripts/hooks/commit-msg"} {
		info, err := service.Stat(f)
		if err != nil || info.Mode().Perm()&0111 == 0 {
			t.Fatalf("%s: %v %v", f, info, err)
		}
	}
	run(dest, "go", "test", "./...")
	run(filepath.Join(dest, "api"), "go", "test", "./...")
}
