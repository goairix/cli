package scaffold

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanUpgradeFromV030PreservesCustomBusinessCode(t *testing.T) {
	oldPack, err := readPack(legacy030Archive, TemplateLock{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := NewProject(oldPack, "demo", "example.com/team/demo", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := oldPack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	// Customize README.md and delete a sample Hello file to verify business edits are preserved.
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# My Custom Service\n"), 0644); err != nil {
		t.Fatal(err)
	}
	helloPath := filepath.Join(dir, "internal/domain/hello/model/greeting.go")
	if _, err := os.Stat(helloPath); err == nil {
		_ = os.Remove(helloPath)
	}

	changes, err := PlanUpgrade(t.Context(), dir)
	if err != nil {
		t.Fatalf("PlanUpgrade failed: %v", err)
	}
	paths := changes.Paths()
	if len(paths) == 0 {
		t.Fatal("expected upgrade changes from v0.3.0 to current pack")
	}
	foundRecord := false
	for _, name := range paths {
		if name == "README.md" {
			t.Fatal("PlanUpgrade must not overwrite customized README.md")
		}
		if strings.HasSuffix(name, "greeting.go") {
			t.Fatal("PlanUpgrade must not resurrect deleted Hello business file")
		}
		if name == recordPath {
			foundRecord = true
		}
	}
	if !foundRecord {
		t.Fatal("PlanUpgrade must update .goairix.yaml lock")
	}
}

func TestPlanUpgradeFullWithModuleAddMigratesToLatestApp(t *testing.T) {
	oldPack, err := readPack(legacy030Archive, TemplateLock{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	allComponents := []string{
		"config-center", "database", "gateway", "grpc-client", "grpc-server",
		"health", "http", "mq", "observability", "redis", "registry", "storage", "websocket",
	}
	p, err := NewProject(oldPack, "demo", "example.com/team/demo", allComponents)
	if err != nil {
		t.Fatal(err)
	}
	files, err := oldPack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Verify `goairix module add product` on a pre-v1.0 project emits rpc/metadata compatible code.
	modPlan, err := PlanModuleWithOptions(t.Context(), dir, "product", ModuleOptions{})
	if err != nil {
		t.Fatalf("PlanModuleWithOptions on v0.3.0 project failed: %v", err)
	}
	productGRPC, ok := modPlan.files["internal/interfaces/grpc/service/product.go"]
	if !ok {
		t.Fatal("expected internal/interfaces/grpc/service/product.go from module add")
	}
	if !strings.Contains(string(productGRPC.After.Data), `"github.com/goairix/rpc/metadata"`) {
		t.Fatalf("expected legacy rpc/metadata import on v0.3.0 project, got:\n%s", productGRPC.After.Data)
	}
	// Materialize the module plan into dir (including internal/di/module.go injection).
	for rel, rep := range modPlan.files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, rep.After.Data, rep.After.Mode); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Customize internal/interfaces/grpc/grpc.go to bind both helloService and productService using v0.x API.
	customGRPC := `package grpc

import (
	"github.com/goairix/rpc"
	"github.com/goairix/rpc/metadata"

	commonv1 "example.com/team/demo/api/generated/go/proto/common/v1"
	v1 "example.com/team/demo/api/generated/go/proto/hello/v1"
	productv1 "example.com/team/demo/api/generated/go/proto/product/v1"
	"example.com/team/demo/internal/interfaces/grpc/service"
)

type ServiceRegistry struct {
	helloService   *service.HelloService
	productService *service.ProductService
}

func NewServiceRegistry(
	helloService *service.HelloService,
	productService *service.ProductService,
) *ServiceRegistry {
	return &ServiceRegistry{
		helloService:   helloService,
		productService: productService,
	}
}

func (registry *ServiceRegistry) Bind(srv rpc.LocalServer) ([]metadata.ServiceRegisterMetadata, error) {
	if err := srv.Bind(registry.helloService, v1.RegisterHelloServiceServer); err != nil {
		return nil, err
	}
	if err := srv.Bind(registry.helloService, commonv1.RegisterMetadataServiceServer); err != nil {
		return nil, err
	}
	if err := srv.Bind(registry.productService, productv1.RegisterProductServiceServer); err != nil {
		return nil, err
	}
	return []metadata.ServiceRegisterMetadata{
		registry.helloService.RegisterMetadata(),
		registry.productService.RegisterMetadata(),
	}, nil
}
`
	if err := os.WriteFile(filepath.Join(dir, "internal/interfaces/grpc/grpc.go"), []byte(customGRPC), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Customize internal/infrastructure/migration/migration.go with an extra business migration and custom Seed().
	customMigration := `package migration

import (
	"context"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"example.com/team/demo/internal/infrastructure/persistence/entity/hello"
	"example.com/team/demo/internal/infrastructure/persistence/entity/product"
)

func migrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		{
			ID:       "0001_hello_greeting",
			Migrate:  func(db *gorm.DB) error { return db.AutoMigrate(&hello.HelloGreeting{}) },
			Rollback: func(db *gorm.DB) error { return db.Migrator().DropTable(&hello.HelloGreeting{}) },
		},
		{
			ID:       "0002_product",
			Migrate:  func(db *gorm.DB) error { return db.AutoMigrate(&product.Product{}) },
			Rollback: func(db *gorm.DB) error { return db.Migrator().DropTable(&product.Product{}) },
		},
	}
}

func Migrate(ctx context.Context, db *gorm.DB) error {
	return gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, migrations()).Migrate()
}

func Rollback(ctx context.Context, db *gorm.DB, version ...string) error {
	m := gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, migrations())
	if len(version) > 0 {
		return m.RollbackTo(version[0])
	}
	return m.RollbackLast()
}

func Seed(ctx context.Context, db *gorm.DB) error {
	return nil
}
`
	if err := os.WriteFile(filepath.Join(dir, "internal/infrastructure/migration/migration.go"), []byte(customMigration), 0644); err != nil {
		t.Fatal(err)
	}

	// 4. PlanUpgrade to latest embedded pack.
	changes, err := PlanUpgrade(t.Context(), dir)
	if err != nil {
		t.Fatalf("PlanUpgrade failed on full project with module add: %v", err)
	}

	// Verify all new lifecycle and migration lock files are added.
	mustContain := []string{
		"internal/infrastructure/pkg/lifecycle/lifecycle_test.go",
		"internal/infrastructure/pkg/lifecycle/manager.go",
		"internal/infrastructure/pkg/lifecycle/migrate_lock.go",
		"internal/infrastructure/pkg/lifecycle/netip.go",
		"internal/infrastructure/pkg/lifecycle/probe_server.go",
		"internal/infrastructure/pkg/lifecycle/state.go",
		"internal/infrastructure/migration/lock_test.go",
		"internal/infrastructure/migration/migration.go",
		"internal/infrastructure/server/health/server.go",
		"internal/infrastructure/server/health/server_test.go",
		"internal/infrastructure/server/grpc/server.go",
		"internal/infrastructure/server/listener.go",
		"internal/di/provider/gateway.go",
		"internal/interfaces/grpc/grpc.go",
		"internal/interfaces/grpc/service/product.go",
		"cmd/app/app.go",
		"cmd/app/process_test.go",
		"Dockerfile",
		"go.mod",
		recordPath,
	}
	for _, want := range mustContain {
		if _, ok := changes.files[want]; !ok {
			t.Errorf("expected %s in upgrade ChangeSet", want)
		}
	}

	// Verify migrated product gRPC adapter parses cleanly and uses rpc/naming.
	prodAfter := string(changes.files["internal/interfaces/grpc/service/product.go"].After.Data)
	if _, err := parser.ParseFile(token.NewFileSet(), "product.go", prodAfter, parser.ParseComments); err != nil {
		t.Fatalf("migrated product.go failed to parse: %v\n%s", err, prodAfter)
	}
	if strings.Contains(prodAfter, "rpc/metadata") || strings.Contains(prodAfter, "UnimplementedServiceRegister") || strings.Contains(prodAfter, "AppName:") {
		t.Fatalf("migrated product.go still contains legacy metadata references:\n%s", prodAfter)
	}
	if !strings.Contains(prodAfter, `"github.com/goairix/rpc/naming"`) || !strings.Contains(prodAfter, "naming.Instance") || !strings.Contains(prodAfter, "naming.DefaultWeight") {
		t.Fatalf("migrated product.go missing v1 naming.Instance fields:\n%s", prodAfter)
	}

	// Verify migrated grpc.go parses cleanly and preserves both helloService and productService.
	grpcAfter := string(changes.files["internal/interfaces/grpc/grpc.go"].After.Data)
	if _, err := parser.ParseFile(token.NewFileSet(), "grpc.go", grpcAfter, parser.ParseComments); err != nil {
		t.Fatalf("migrated grpc.go failed to parse: %v\n%s", err, grpcAfter)
	}
	if strings.Contains(grpcAfter, "rpc/metadata") || strings.Contains(grpcAfter, "rpc.LocalServer") || strings.Contains(grpcAfter, "srv.Bind(") {
		t.Fatalf("migrated grpc.go still contains v0.x rpc API:\n%s", grpcAfter)
	}
	for _, snippet := range []string{
		"func (registry *ServiceRegistry) Bind(srv rpc.Server) ([]naming.Instance, error)",
		"v1.RegisterHelloServiceServer",
		"commonv1.RegisterMetadataServiceServer",
		"productv1.RegisterProductServiceServer",
		"registry.productService.RegisterMetadata()",
	} {
		if !strings.Contains(grpcAfter, snippet) {
			t.Errorf("migrated grpc.go missing %q:\n%s", snippet, grpcAfter)
		}
	}

	// Verify migration.go adds withMigrationLock while preserving 0002_product and custom Seed().
	migAfter := string(changes.files["internal/infrastructure/migration/migration.go"].After.Data)
	if _, err := parser.ParseFile(token.NewFileSet(), "migration.go", migAfter, parser.ParseComments); err != nil {
		t.Fatalf("merged migration.go failed to parse: %v\n%s", err, migAfter)
	}
	for _, snippet := range []string{
		"lifecycle.WithPGAdvisoryLock",
		"withMigrationLock(ctx, db",
		`"0002_product"`,
		"func Seed(ctx context.Context, db *gorm.DB) error {\n\treturn nil\n}",
	} {
		if !strings.Contains(migAfter, snippet) {
			t.Errorf("merged migration.go missing %q:\n%s", snippet, migAfter)
		}
	}

	// Verify go.mod bumps rpc, registry, and gateway/sdk to v1.0.0.
	goModAfter := string(changes.files["go.mod"].After.Data)
	for _, dep := range []string{
		"github.com/goairix/rpc v1.0.0",
		"github.com/goairix/registry v1.0.0",
		"github.com/goairix/gateway/sdk v1.0.0",
	} {
		if !strings.Contains(goModAfter, dep) {
			t.Errorf("upgraded go.mod missing %q:\n%s", dep, goModAfter)
		}
	}

	// Verify internal/di/module.go was not stripped of ProductModuleSet.
	if modRep, touched := changes.files["internal/di/module.go"]; touched {
		if !strings.Contains(string(modRep.After.Data), "ProductModuleSet") {
			t.Fatalf("upgrade dropped ProductModuleSet from internal/di/module.go:\n%s", modRep.After.Data)
		}
	}
}

func TestMigrateLegacyGRPCServiceAdapterRejectsUnsupportedAppNameRead(t *testing.T) {
	src := `package service

import (
	"github.com/goairix/rpc/metadata"
)

type OrderService struct {
	metadata.UnimplementedServiceRegister
	meta metadata.ServiceRegisterMetadata
}

func (s *OrderService) App() string {
	return s.meta.AppName
}
`
	_, changed, unresolved := migrateLegacyGRPCServiceAdapter("internal/interfaces/grpc/service/order.go", []byte(src))
	if changed {
		t.Fatal("expected migration to refuse rewriting when .AppName is read")
	}
	if len(unresolved) == 0 {
		t.Fatal("expected unresolved reason describing removed .AppName field")
	}
}

func TestPlanModuleOnLatestPackUsesRPCNaming(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := NewProject(pack, "demo", "example.com/team/demo", []string{"grpc-server", "registry"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	modPlan, err := PlanModuleWithOptions(t.Context(), dir, "billing", ModuleOptions{})
	if err != nil {
		t.Fatalf("PlanModuleWithOptions failed: %v", err)
	}
	billingGRPC := string(modPlan.files["internal/interfaces/grpc/service/billing.go"].After.Data)
	if !strings.Contains(billingGRPC, `"github.com/goairix/rpc/naming"`) || !strings.Contains(billingGRPC, "naming.Instance") {
		t.Fatalf("expected v1 rpc/naming in new project module adapter, got:\n%s", billingGRPC)
	}
}
