package stack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack"
)

func TestGatewayConfigOnlyMountedAtRuntime(t *testing.T) {
	f := newRuntimeFixture(t)
	checkout := cloneFixture(t, f.root, "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d")
	f.edit(func(m *stack.Manifest) {
		m.Gateway = &stack.Gateway{Mode: "managed", Path: filepath.Base(checkout), Listen: freeAddr(t), Discovery: "static", ConfigFrom: stack.ConfigFrom{Type: "file"}}
	})
	const config = "server: {shutdown_timeout: 13s}\n"
	if err := os.WriteFile(filepath.Join(checkout, "gateway.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	recipe := filepath.Join(checkout, "deploy", "docker", "gateway.Dockerfile")
	b, err := os.ReadFile(recipe)
	if err != nil {
		t.Fatal(err)
	}
	// An assertion in the builder also covers intermediate layers and COPY . .
	src := strings.Replace(string(b), "COPY . .", "COPY . .\nRUN test ! -e /src/gateway.yaml", 1)
	if src == string(b) {
		t.Fatal("missing builder COPY in fixture")
	}
	if err := os.WriteFile(recipe, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "up")
	id := f.run("docker", "inspect", "--format", "{{.Image}}", f.project+"-gateway")
	container := f.run("docker", "create", id)
	defer f.run("docker", "rm", container)
	dst := filepath.Join(f.base, "image-config")
	out, err := localRun(f.root, nil, "docker", "cp", container+":/etc/gateway/gateway.yaml", dst)
	if err == nil || !strings.Contains(out, "Could not find") {
		t.Fatalf("expected no gateway config in image: %s %v", out, err)
	}
	f.run("docker", "cp", f.project+"-gateway:/etc/gateway/gateway.yaml", dst)
	mounted, err := os.ReadFile(dst)
	if err != nil || !strings.Contains(string(mounted), "13s") {
		t.Fatalf("missing project policy in runtime mount: %v", err)
	}
}
