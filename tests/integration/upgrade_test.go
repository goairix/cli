package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

// Exercise the full CLI upgrade pipeline on a v0.3.0 project that already added a business module:
// legacy `module add` -> `goairix upgrade --dry-run` -> `goairix upgrade` (buf + wire + tidy + build + test)
// -> `go test -race ./...` -> idempotent second `goairix upgrade --dry-run`.
func TestUpgradeV030ProjectWithBusinessModule(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "goairix")
	run := func(cwd, name string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=auto")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	run("../..", "go", "build", "-o", bin, "./cmd/goairix")

	// Resolve the embedded offline v0.3.0 historical pack and materialize a service with gRPC + health + database + gateway.
	oldPack, err := scaffold.ResolvePack(t.Context(), scaffold.TemplateLock{
		Version:   "v0.3.0",
		SHA256:    "2b650b9c2f8c5fbacbe32f497da662fc4e9acae3ed23a34ccdcfc8bebb623081",
		AppCommit: "5893996e1a64852f45ae20b6871c43b9f356f449",
	})
	if err != nil {
		t.Fatalf("ResolvePack(v0.3.0): %v", err)
	}
	proj, err := scaffold.NewProject(oldPack, "legacy-demo", "corp.example/legacy/demo", []string{
		"http", "grpc-server", "health", "database", "gateway", "registry",
	})
	if err != nil {
		t.Fatalf("NewProject(v0.3.0): %v", err)
	}
	files, err := oldPack.Render(proj)
	if err != nil {
		t.Fatalf("Render(v0.3.0): %v", err)
	}
	root := filepath.Join(dir, "legacy-demo")
	for rel, f := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate an existing business module generated before upgrading to v1.0/lifecycle
	// (a minimal application service + the exact v0.x rpc/metadata gRPC adapter emitted by `goairix module add`).
	prodAdapter := `package service

import (
	"cmp"

	"github.com/goairix/rpc/metadata"

	application "corp.example/legacy/demo/internal/application/product/service"
	"corp.example/legacy/demo/internal/infrastructure/config"
)

type ProductService struct {
	metadata.UnimplementedServiceRegister
	application application.ProductApplicationService
	meta        metadata.ServiceRegisterMetadata
}

func NewProductService(service application.ProductApplicationService, cfg *config.Config) *ProductService {
	return &ProductService{
		application: service,
		meta: metadata.ServiceRegisterMetadata{
			AppName:     cfg.App.Name,
			ServiceName: cfg.App.Name + ".ProductService",
			Version:     cmp.Or(cfg.App.Version, metadata.DefaultVersion),
			Env:         cfg.App.Environment,
		},
	}
}

func (s *ProductService) RegisterMetadata() metadata.ServiceRegisterMetadata { return s.meta }
`
	// Write a minimal product application service + legacy gRPC adapter so go build/test compiles it.
	if err := os.MkdirAll(filepath.Join(root, "internal/application/product/service"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(root, "internal/application/product/service/product.go"),
		[]byte("package service\n\ntype ProductApplicationService interface{}\n"),
		0644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal/interfaces/grpc/service/product.go"), []byte(prodAdapter), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Preview upgrade with --dry-run.
	preview := run(root, bin, "upgrade", "--dry-run")
	for _, want := range []string{
		"internal/infrastructure/pkg/lifecycle/manager.go",
		"internal/infrastructure/migration/lock_test.go",
		"internal/interfaces/grpc/service/product.go",
	} {
		if !strings.Contains(preview, want) {
			t.Fatalf("upgrade --dry-run missing %s:\n%s", want, preview)
		}
	}

	// 2. Apply upgrade end-to-end (runs buf, wire, go mod tidy, go build ./..., go test ./...).
	run(root, bin, "upgrade", "--yes")

	// 3. Verify the upgraded service passes `go test -race ./...` including lifecycle, health probes, and migration lock tests.
	run(root, "go", "test", "-race", "-count=1", "./...")

	// 4. Verify product.go was migrated to rpc/naming.
	migratedProd, err := os.ReadFile(filepath.Join(root, "internal/interfaces/grpc/service/product.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(migratedProd), `"github.com/goairix/rpc/naming"`) || strings.Contains(string(migratedProd), "rpc/metadata") {
		t.Fatalf("unexpected migrated product.go:\n%s", migratedProd)
	}

	// 5. Verify a second `goairix upgrade --dry-run` reports already up to date.
	again := run(root, bin, "upgrade", "--dry-run")
	if !strings.Contains(again, "already on the latest template") && !strings.Contains(again, "已是最新模板") {
		t.Fatalf("expected up-to-date message after upgrade, got:\n%s", again)
	}
}
