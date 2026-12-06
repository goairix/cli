package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddHealthWithManualRepositoryBinding(t *testing.T) {
	parent := t.TempDir()
	bin := filepath.Join(parent, "goairix")
	runAt(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	runAt(t, parent, bin, "new", "custom", "--go-module", "example.org/custom", "--components", "http")
	project := filepath.Join(parent, "custom")
	// The project owns the repository contract and keeps its own business Wire set.
	repo := filepath.Join(project, "internal/domain/hello/repository")
	if err := os.Rename(filepath.Join(repo, "hello.go"), filepath.Join(repo, "custom.go")); err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(project, "internal/di/modules/hello.go")
	before := string(fileBytes(t, module))
	out := runAt(t, project, bin, "add", "redis", "health")
	if !strings.Contains(out, "Manual application binding") || string(fileBytes(t, module)) != before {
		t.Fatal("add must leave the business repository binding to the project")
	}
	if result := runAt(t, project, "go", "test", "-count=1", "-v", "-run", "^TestHealthOnlyProcess$", "./cmd/app"); !strings.Contains(result, "--- PASS: TestHealthOnlyProcess") {
		t.Fatalf("health listener was not installed: %s", result)
	}
}
