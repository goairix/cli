package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestBuildAndStackBuildCLI(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Build CLI Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "build@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Build CLI Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "build@example.org")

	parent := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--go-module-prefix", "example.com/shop"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "shop")

	for _, name := range []string{"billing", "order"} {
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "service", "new", name, "--components", "http,health"}, nil, &out, false); err != nil {
			t.Fatalf("service new %s failed: %v\n%s", name, err, out.String())
		}
	}

	// Standalone `goairix build --dry-run --json` inside service directory.
	svcDir := filepath.Join(ws, "billing")
	out.Reset()
	if err := Run(t.Context(), svcDir, []string{
		"build", "--tag", "v1.0.0", "--registry", "ghcr.io/acme", "--platform", "amd64", "--build-arg", "FOO=bar", "--dry-run", "--json",
	}, nil, &out, false); err != nil {
		t.Fatalf("standalone build --dry-run failed: %v\n%s", err, out.String())
	}
	var svcRep stack.ImageBuildReport
	if err := json.Unmarshal(out.Bytes(), &svcRep); err != nil {
		t.Fatalf("invalid build JSON: %v\n%s", err, out.String())
	}
	if svcRep.Mode != "service" || len(svcRep.Targets) != 1 || svcRep.Targets[0].Image != "ghcr.io/acme/billing:v1.0.0" {
		t.Fatalf("unexpected standalone build report: %+v", svcRep)
	}

	// Workspace `goairix stack build --dry-run --json` builds all services.
	out.Reset()
	if err := Run(t.Context(), ws, []string{
		"stack", "build", "--format", "{registry}/{workspace}-{service}:{tag}", "--registry", "registry.example.com/team", "--tag", "v2.0.0", "--dry-run", "--json",
	}, nil, &out, false); err != nil {
		t.Fatalf("stack build all --dry-run failed: %v\n%s", err, out.String())
	}
	var wsRep stack.ImageBuildReport
	if err := json.Unmarshal(out.Bytes(), &wsRep); err != nil {
		t.Fatalf("invalid stack build JSON: %v\n%s", err, out.String())
	}
	if wsRep.Mode != "workspace" || len(wsRep.Targets) != 2 {
		t.Fatalf("unexpected workspace build report: %+v", wsRep)
	}

	// Workspace subset `goairix stack build order --platform all --push --dry-run`.
	out.Reset()
	if err := Run(t.Context(), ws, []string{
		"--lang=zh", "stack", "build", "order", "--platform", "all", "--push", "--dry-run",
	}, nil, &out, false); err != nil {
		t.Fatalf("stack build subset --dry-run failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "shop-order:latest") || !strings.Contains(out.String(), "linux/amd64,linux/arm64") {
		t.Fatalf("unexpected dry-run output:\n%s", out.String())
	}

	// Verify generated Dockerfile exists inside newly created service.
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pack.Catalog.Components["http"]; !ok {
		t.Fatal("expected http component in catalog")
	}
	if _, err := os.Stat(filepath.Join(svcDir, "Dockerfile")); err != nil {
		t.Fatalf("expected Dockerfile in scaffolded service: %v", err)
	}
}
