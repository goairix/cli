package stack_test

import (
	"os"
	"os/exec"
	"path/filepath"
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
	run(root, binary, "stack", "service", "new", "inventory", "--go-module", "example.com/shop/inventory", "--components", "grpc-server", "--dir", dest)
	m, err := stack.Load(root)
	if err != nil || m.Services["inventory"].Path != "../shop API" {
		t.Fatalf("registration = %+v, %v", m.Services, err)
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
	if err != nil || p.Template != pack.Lock || p.Name != "inventory" {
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
