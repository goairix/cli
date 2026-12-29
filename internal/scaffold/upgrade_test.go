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

func TestMergeMigrationGoPreservingCustomSeedFromUnformattedV140Template(t *testing.T) {
	// Exact unformatted v1.4.0 migration.go.tmpl rendering (2-space indent in migrations, compact Rollback).
	base := []byte(`package migration

import (
	"context"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"example.com/team/demo/internal/infrastructure/persistence/entity/hello"
)

// migrations returns fresh steps for every startup, including a retry after failure.
func migrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
  {
		ID: "0001_hello_greeting",
		Migrate: func(db *gorm.DB) error { return db.AutoMigrate(&hello.HelloGreeting{}) },
		Rollback: func(db *gorm.DB) error { return db.Migrator().DropTable(&hello.HelloGreeting{}) },
	},
 }
}

func Migrate(ctx context.Context, db *gorm.DB) error {
	return gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, migrations()).Migrate()
}

func Rollback(ctx context.Context, db *gorm.DB, version ...string) error {
	m := gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, migrations())
	if len(version)>0 { return m.RollbackTo(version[0]) }
	return m.RollbackLast()
}

// Seed leaves a project's existing greeting intact across restarts.
func Seed(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing:true}).
		Create(&hello.HelloGreeting{ID:1,Text:"Hello, {name}!"}).Error
}
`)

	// User replaced hello entity with order entity, ran gofmt, and customized Seed().
	local := []byte(`package migration

import (
	"context"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"example.com/team/demo/internal/infrastructure/persistence/entity/order"
)

func migrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		{
			ID:       "0001_order",
			Migrate:  func(db *gorm.DB) error { return db.AutoMigrate(&order.Order{}) },
			Rollback: func(db *gorm.DB) error { return db.Migrator().DropTable(&order.Order{}) },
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
`)

	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	proj, err := NewProject(pack, "demo", "example.com/team/demo", []string{"database", "health"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	target := files["internal/infrastructure/migration/migration.go"].Data

	merged, preserved, ok := mergeMigrationGoPreservingCustomHooks(base, local, target)
	if !ok {
		t.Fatal("expected mergeMigrationGoPreservingCustomHooks to succeed on unformatted v1.4.0 baseline")
	}
	if len(preserved) != 1 || preserved[0] != "Seed()" {
		t.Fatalf("expected preserved=[Seed()], got %v", preserved)
	}
	out := string(merged)
	if _, err := parser.ParseFile(token.NewFileSet(), "migration.go", out, parser.ParseComments); err != nil {
		t.Fatalf("merged migration.go failed to parse: %v\n%s", err, out)
	}
	for _, want := range []string{
		"lifecycle.WithPGAdvisoryLock",
		"withMigrationLock(ctx, db",
		`"0001_order"`,
		"func Seed(ctx context.Context, db *gorm.DB) error {\n\treturn nil\n}",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("merged migration.go missing %q:\n%s", want, out)
		}
	}
}

func TestMigrateLegacyGRPCServiceAdapterEdgeCases(t *testing.T) {
	t.Run("single-line composite literal with only AppName and no trailing comma", func(t *testing.T) {
		src := `package service

import "github.com/goairix/rpc/metadata"

type Svc struct {
	metadata.UnimplementedServiceRegister
	meta metadata.ServiceRegisterMetadata
}

func NewSvc() *Svc {
	return &Svc{meta: metadata.ServiceRegisterMetadata{AppName: "demo"}}
}
`
		got, changed, unresolved := migrateLegacyGRPCServiceAdapter("svc.go", []byte(src))
		if !changed || len(unresolved) > 0 {
			t.Fatalf("expected clean migration, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "svc.go", got, parser.ParseComments); err != nil {
			t.Fatalf("migrated code failed to parse: %v\n%s", err, got)
		}
		if !strings.Contains(string(got), "Weight: naming.DefaultWeight") || strings.Contains(string(got), "AppName") {
			t.Fatalf("unexpected migrated output:\n%s", got)
		}
	})

	t.Run("comment containing comma after last element without trailing comma", func(t *testing.T) {
		src := `package service

import "github.com/goairix/rpc/metadata"

func NewMeta() metadata.ServiceRegisterMetadata {
	return metadata.ServiceRegisterMetadata{
		ServiceName: "demo.Svc" /* a, b */}
}
`
		got, changed, unresolved := migrateLegacyGRPCServiceAdapter("svc.go", []byte(src))
		if !changed || len(unresolved) > 0 {
			t.Fatalf("expected clean migration, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "svc.go", got, parser.ParseComments); err != nil {
			t.Fatalf("migrated code failed to parse: %v\n%s", err, got)
		}
		if !strings.Contains(string(got), "Weight:") || !strings.Contains(string(got), "naming.DefaultWeight") {
			t.Fatalf("expected Weight field added:\n%s", got)
		}
	})

	t.Run("naming identifier collision falls back to rpcnaming alias", func(t *testing.T) {
		src := `package service

import "github.com/goairix/rpc/metadata"

type Svc struct {
	metadata.UnimplementedServiceRegister
	meta metadata.ServiceRegisterMetadata
}

func NewSvc(naming string) *Svc {
	return &Svc{meta: metadata.ServiceRegisterMetadata{
		AppName:     "demo",
		ServiceName: naming,
		Version:     metadata.DefaultVersion,
	}}
}
`
		got, changed, unresolved := migrateLegacyGRPCServiceAdapter("svc.go", []byte(src))
		if !changed || len(unresolved) > 0 {
			t.Fatalf("expected clean aliased migration, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		out := string(got)
		if _, err := parser.ParseFile(token.NewFileSet(), "svc.go", out, parser.ParseComments); err != nil {
			t.Fatalf("migrated code failed to parse: %v\n%s", err, out)
		}
		for _, want := range []string{
			`rpcnaming "github.com/goairix/rpc/naming"`,
			"meta rpcnaming.Instance",
			"rpcnaming.DefaultWeight",
			"ServiceName: naming",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in migrated output:\n%s", want, out)
			}
		}
	})

	t.Run("indirect copy m := s.meta followed by m.AppName is rejected", func(t *testing.T) {
		src := `package service

import "github.com/goairix/rpc/metadata"

type Svc struct {
	meta metadata.ServiceRegisterMetadata
}

func (s *Svc) App() string {
	m := s.meta
	return m.AppName
}
`
		_, changed, unresolved := migrateLegacyGRPCServiceAdapter("svc.go", []byte(src))
		if changed || len(unresolved) == 0 {
			t.Fatalf("expected indirect .AppName read to be rejected, changed=%v unresolved=%v", changed, unresolved)
		}
	})

	t.Run("custom test file under internal/interfaces/grpc/service is also migrated", func(t *testing.T) {
		oldPack, err := readPack(legacy030Archive, TemplateLock{})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		p, err := NewProject(oldPack, "demo", "example.com/team/demo", []string{"grpc-server"})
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
		testFile := `package service

import (
	"testing"

	"github.com/goairix/rpc/metadata"
)

func TestMeta(t *testing.T) {
	var m metadata.ServiceRegisterMetadata
	_ = m.ServiceName
}
`
		if err := os.WriteFile(filepath.Join(dir, "internal/interfaces/grpc/service/custom_test.go"), []byte(testFile), 0644); err != nil {
			t.Fatal(err)
		}
		changes, err := PlanUpgrade(t.Context(), dir)
		if err != nil {
			t.Fatalf("PlanUpgrade failed: %v", err)
		}
		rep, ok := changes.files["internal/interfaces/grpc/service/custom_test.go"]
		if !ok {
			t.Fatal("expected custom_test.go to be included in upgrade ChangeSet")
		}
		out := string(rep.After.Data)
		if !strings.Contains(out, `"github.com/goairix/rpc/naming"`) || !strings.Contains(out, "naming.Instance") {
			t.Fatalf("expected custom_test.go migrated to rpc/naming, got:\n%s", out)
		}
	})
}

func TestMigrateLegacyGRPCRegistryWithNamingCollision(t *testing.T) {
	local := []byte(`package grpc

import (
	"example.com/pkg/naming"
	"github.com/goairix/rpc"
	"github.com/goairix/rpc/metadata"

	productv1 "example.com/team/demo/api/generated/go/proto/product/v1"
	"example.com/team/demo/internal/interfaces/grpc/service"
)

type ServiceRegistry struct {
	productService *service.ProductService
}

func (registry *ServiceRegistry) Bind(srv rpc.LocalServer) ([]metadata.ServiceRegisterMetadata, error) {
	_ = naming.Format("x")
	if err := srv.Bind(registry.productService, productv1.RegisterProductServiceServer); err != nil {
		return nil, err
	}
	return []metadata.ServiceRegisterMetadata{registry.productService.RegisterMetadata()}, nil
}
`)
	got, ok := migrateLegacyGRPCRegistry(local)
	if !ok {
		t.Fatal("expected migrateLegacyGRPCRegistry to succeed with naming import collision")
	}
	out := string(got)
	if _, err := parser.ParseFile(token.NewFileSet(), "grpc.go", out, parser.ParseComments); err != nil {
		t.Fatalf("migrated grpc.go failed to parse: %v\n%s", err, out)
	}
	for _, want := range []string{
		`rpcnaming "github.com/goairix/rpc/naming"`,
		"func (registry *ServiceRegistry) Bind(srv rpc.Server) ([]rpcnaming.Instance, error)",
		"return []rpcnaming.Instance{registry.productService.RegisterMetadata()}, nil",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in migrated grpc.go:\n%s", want, out)
		}
	}
}

func TestMergeMigrationGoPreservingCustomMigrateAndSeed(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	proj, err := NewProject(pack, "companion", "example.com/team/companion", []string{"database", "health"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	target := files["internal/infrastructure/migration/migration.go"].Data

	base := []byte(`package migration

import (
	"context"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"example.com/team/companion/internal/infrastructure/persistence/entity/hello"
)

func migrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		{
			ID:       "0001_hello_greeting",
			Migrate:  func(db *gorm.DB) error { return db.AutoMigrate(&hello.HelloGreeting{}) },
			Rollback: func(db *gorm.DB) error { return db.Migrator().DropTable(&hello.HelloGreeting{}) },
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
	return db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&hello.HelloGreeting{ID: 1, Text: "Hello, {name}!"}).Error
}
`)

	local := []byte(`package migration

import (
	"context"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

func migrations() []*gormigrate.Migration {
	return nil
}

func Migrate(ctx context.Context, db *gorm.DB) error {
	steps := migrations()
	if len(steps) == 0 {
		return nil
	}
	return gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, steps).Migrate()
}

func Rollback(ctx context.Context, db *gorm.DB, version ...string) error {
	steps := migrations()
	if len(steps) == 0 {
		return nil
	}
	m := gormigrate.New(db.WithContext(ctx), gormigrate.DefaultOptions, steps)
	if len(version) > 0 {
		return m.RollbackTo(version[0])
	}
	return m.RollbackLast()
}

func Seed(_ context.Context, _ *gorm.DB) error {
	return nil
}
`)

	merged, preserved, ok := mergeMigrationGoPreservingCustomHooks(base, local, target)
	if !ok {
		t.Fatal("expected mergeMigrationGoPreservingCustomHooks to succeed when both Migrate and Seed are customized")
	}
	if len(preserved) != 2 || preserved[0] != "Migrate()" || preserved[1] != "Seed()" {
		t.Fatalf("expected preserved=[Migrate() Seed()], got %v", preserved)
	}
	out := string(merged)
	if _, err := parser.ParseFile(token.NewFileSet(), "migration.go", out, parser.ParseComments); err != nil {
		t.Fatalf("merged migration.go failed to parse: %v\n%s", err, out)
	}
	for _, want := range []string{
		"func withMigrationLock(",
		"lifecycle.WithPGAdvisoryLock",
		"if len(steps) == 0",
		"func Seed(_ context.Context, _ *gorm.DB) error",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("merged migration.go missing %q:\n%s", want, out)
		}
	}
}

func TestMigrateLegacyGRPCRegistryNestedConditionalBindings(t *testing.T) {
	local := []byte(`package grpc

import (
	"github.com/goairix/rpc"
	"github.com/goairix/rpc/metadata"

	authv1 "example.com/team/passport/api/generated/go/proto/auth/v1"
	commonv1 "example.com/team/passport/api/generated/go/proto/common/v1"
	smsv1 "example.com/team/passport/api/generated/go/proto/sms/v1"
	"example.com/team/passport/internal/interfaces/grpc/service"
)

type ServiceRegistry struct {
	authService *service.AuthService
	smsService  *service.SmsService
}

func (registry *ServiceRegistry) Bind(srv rpc.LocalServer) ([]metadata.ServiceRegisterMetadata, error) {
	registered := make([]metadata.ServiceRegisterMetadata, 0, 2)
	var metadataOwner commonv1.MetadataServiceServer

	if registry.authService != nil {
		if err := srv.Bind(registry.authService, authv1.RegisterAuthServiceServer); err != nil {
			return nil, err
		}
		registered = append(registered, registry.authService.RegisterMetadata())
		metadataOwner = registry.authService
	}
	if registry.smsService != nil {
		if err := srv.Bind(registry.smsService, smsv1.RegisterSmsServiceServer); err != nil {
			return nil, err
		}
		registered = append(registered, registry.smsService.RegisterMetadata())
		if metadataOwner == nil {
			metadataOwner = registry.smsService
		}
	}
	if metadataOwner != nil {
		if err := srv.Bind(metadataOwner, commonv1.RegisterMetadataServiceServer); err != nil {
			return nil, err
		}
	}
	return registered, nil
}
`)
	got, ok := migrateLegacyGRPCRegistry(local)
	if !ok {
		t.Fatal("expected migrateLegacyGRPCRegistry to migrate nested conditional bindings")
	}
	out := string(got)
	if _, err := parser.ParseFile(token.NewFileSet(), "grpc.go", out, parser.ParseComments); err != nil {
		t.Fatalf("migrated grpc.go failed to parse: %v\n%s", err, out)
	}
	for _, want := range []string{
		`"github.com/goairix/rpc/naming"`,
		"func (registry *ServiceRegistry) Bind(srv rpc.Server) ([]naming.Instance, error)",
		"registered := make([]naming.Instance, 0, 2)",
		"rpc.RegisterService[authv1.AuthServiceServer](",
		"rpc.RegisterService[smsv1.SmsServiceServer](",
		"rpc.RegisterService[commonv1.MetadataServiceServer](",
		"authv1.RegisterAuthServiceServer",
		"smsv1.RegisterSmsServiceServer",
		"commonv1.RegisterMetadataServiceServer",
		"rpc.WithServiceName(meta.ServiceName)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("migrated grpc.go missing %q:\n%s", want, out)
		}
	}
}

func TestMigrateLegacyGRPCServiceAdapterLiftsAppNameForMetadataMethod(t *testing.T) {
	src := `package service

import (
	"cmp"
	"context"

	"github.com/goairix/rpc/metadata"

	commonv1 "example.com/team/passport/api/generated/go/proto/common/v1"
	"example.com/team/passport/internal/infrastructure/config"
)

type AuthService struct {
	metadata.UnimplementedServiceRegister
	commonv1.UnimplementedMetadataServiceServer
	metadata metadata.ServiceRegisterMetadata
}

func NewAuthService(cfg *config.Config) *AuthService {
	return &AuthService{
		metadata: metadata.ServiceRegisterMetadata{
			AppName:     cfg.App.Name,
			ServiceName: cfg.App.Name + ".v1.AuthService",
			Version:     cmp.Or(cfg.App.Version, metadata.DefaultVersion),
			Env:         cfg.App.Environment,
		},
	}
}

func (s *AuthService) RegisterMetadata() metadata.ServiceRegisterMetadata {
	return s.metadata
}

func (s *AuthService) Metadata(context.Context, *commonv1.MetadataRequest) (*commonv1.MetadataResponse, error) {
	meta := s.RegisterMetadata()
	return &commonv1.MetadataResponse{
		Metadata: &commonv1.Metadata{
			AppName:     meta.AppName,
			ServiceName: meta.ServiceName,
		},
	}, nil
}
`
	got, changed, unresolved := migrateLegacyGRPCServiceAdapter("auth.go", []byte(src))
	if !changed || len(unresolved) > 0 {
		t.Fatalf("expected AppName lift migration to succeed, changed=%v unresolved=%v\n%s", changed, unresolved, got)
	}
	out := string(got)
	if _, err := parser.ParseFile(token.NewFileSet(), "auth.go", out, parser.ParseComments); err != nil {
		t.Fatalf("migrated auth.go failed to parse: %v\n%s", err, out)
	}
	for _, want := range []string{
		`"github.com/goairix/rpc/naming"`,
		"appName  string",
		"appName: cfg.App.Name,",
		"AppName:     s.appName,",
		"naming.DefaultWeight",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("migrated auth.go missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "rpc/metadata") || strings.Contains(out, "meta.AppName") {
		t.Fatalf("migrated auth.go still contains legacy metadata references:\n%s", out)
	}
}

func TestMigrateLegacyRPCLocalServerFile(t *testing.T) {
	t.Run("migrates passport-style grpc_test.go with aliased rpc/config", func(t *testing.T) {
		src := `package grpc_test

import (
	"testing"

	"github.com/goairix/rpc"
	rpcConfig "github.com/goairix/rpc/config"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"go.xiangxiangdao.com/passport/internal/infrastructure/config"
	grpcRegistry "go.xiangxiangdao.com/passport/internal/interfaces/grpc"
	"go.xiangxiangdao.com/passport/internal/interfaces/grpc/service"
)

func TestServiceRegistry_BindPublishesAuthAndSmsV1(t *testing.T) {
	cfg := &config.Config{
		App: config.AppConfig{
			Name:        "passport",
			Environment: "development",
		},
	}
	authSrv := service.NewAuthService(nil, cfg, zap.NewNop())
	smsSrv := service.NewSmsService(nil, cfg, zap.NewNop())
	registry := grpcRegistry.NewServiceRegistry(authSrv, smsSrv)

	srv := rpc.NewLocalServer(&rpcConfig.ServerConfig{ServiceAddr: "127.0.0.1:0"})
	t.Cleanup(func() {
		_ = srv.Shutdown(t.Context())
	})

	metas, err := registry.Bind(srv)
	require.NoError(t, err)
	require.Len(t, metas, 2)
	require.Equal(t, "passport.v1.AuthService", metas[0].ServiceName)
	require.Equal(t, "passport.v1.SmsService", metas[1].ServiceName)
}
`
		got, changed, unresolved := migrateLegacyRPCLocalServerFile("internal/interfaces/grpc/grpc_test.go", []byte(src))
		if !changed || len(unresolved) > 0 {
			t.Fatalf("expected migration to succeed, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		out := string(got)
		if _, err := parser.ParseFile(token.NewFileSet(), "grpc_test.go", out, parser.ParseComments); err != nil {
			t.Fatalf("migrated grpc_test.go failed to parse: %v\n%s", err, out)
		}
		if strings.Contains(out, "rpc/config") || strings.Contains(out, "NewLocalServer") || strings.Contains(out, "rpcConfig") {
			t.Fatalf("migrated grpc_test.go still contains legacy rpc/config or NewLocalServer:\n%s", out)
		}
		for _, want := range []string{
			`srv, srvErr := rpc.NewServer(rpc.WithAddress("127.0.0.1:0"))`,
			"if srvErr != nil {\n\t\tt.Fatal(srvErr)\n\t}",
			`require.Equal(t, "passport.v1.AuthService", metas[0].ServiceName)`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("migrated grpc_test.go missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("migrates nil config, reflection, subtest, assignment, and helper returning error", func(t *testing.T) {
		src := `package grpc_test

import (
	"testing"

	"github.com/goairix/rpc"
	rpcConfig "github.com/goairix/rpc/config"
)

func newHelperServer() (rpc.LocalServer, error) {
	srv := rpc.NewLocalServer(&rpcConfig.ServerConfig{
		ServiceAddr:       "127.0.0.1:0",
		ServiceReflection: true,
	})
	return srv, nil
}

func TestSubtests(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		var srv rpc.LocalServer
		srv = rpc.NewLocalServer(nil)
		_ = srv
	})
	t.Run("closure", func(t *testing.T) {
		makeSrv := func() rpc.LocalServer {
			s := rpc.NewLocalServer(nil)
			return s
		}
		_ = makeSrv()
	})
}
`
		got, changed, unresolved := migrateLegacyRPCLocalServerFile("grpc_test.go", []byte(src))
		if !changed || len(unresolved) > 0 {
			t.Fatalf("expected migration to succeed, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		out := string(got)
		if _, err := parser.ParseFile(token.NewFileSet(), "grpc_test.go", out, parser.ParseComments); err != nil {
			t.Fatalf("migrated grpc_test.go failed to parse: %v\n%s", err, out)
		}
		if strings.Contains(out, "rpc/config") || strings.Contains(out, "LocalServer") {
			t.Fatalf("migrated grpc_test.go still contains legacy symbols:\n%s", out)
		}
		for _, want := range []string{
			"func newHelperServer() (rpc.Server, error)",
			`srv, srvErr := rpc.NewServer(rpc.WithAddress("127.0.0.1:0"), rpc.WithReflection(true))`,
			"return nil, srvErr",
			"var srv rpc.Server",
			"var srvErr error",
			"srv, srvErr = rpc.NewServer()",
			"makeSrv := func() rpc.Server",
			"s, srvErr := rpc.NewServer()",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("migrated grpc_test.go missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("rejects unsupported ServerConfig fields instead of silently dropping them", func(t *testing.T) {
		src := `package grpc_test

import (
	"testing"

	"github.com/goairix/rpc"
	rpcConfig "github.com/goairix/rpc/config"
)

func TestUnsupported(t *testing.T) {
	srv := rpc.NewLocalServer(&rpcConfig.ServerConfig{
		ServiceAddr:           "127.0.0.1:0",
		OtelCollectorEndpoint: "127.0.0.1:4317",
		EtcdConfig:            rpcConfig.EtcdConfig{Endpoints: []string{"127.0.0.1:2379"}},
	})
	_ = srv
}
`
		got, changed, unresolved := migrateLegacyRPCLocalServerFile("grpc_test.go", []byte(src))
		if changed || len(unresolved) == 0 {
			t.Fatalf("expected unresolved conflict for OtelCollectorEndpoint/EtcdConfig, changed=%v unresolved=%v\n%s", changed, unresolved, got)
		}
		if string(got) != src {
			t.Fatal("expected source to remain unchanged on unresolved migration")
		}
	})
}

func TestUpgradeAutoMigratesLegacyGRPCTestFile(t *testing.T) {
	oldPack, err := readPack(legacy030Archive, TemplateLock{})
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	proj, err := NewProject(oldPack, "demo", "example.com/team/demo", []string{"grpc-server", "health"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := oldPack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	for rel, f := range files {
		full := filepath.Join(projectDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate a user-written gRPC test file with CRLF endings using legacy rpc/config + NewLocalServer.
	testFile := "package grpc_test\r\n\r\nimport (\r\n\t\"testing\"\r\n\r\n\t\"github.com/goairix/rpc\"\r\n\trpcConfig \"github.com/goairix/rpc/config\"\r\n)\r\n\r\nfunc TestBind(t *testing.T) {\r\n\tsrv := rpc.NewLocalServer(&rpcConfig.ServerConfig{ServiceAddr: \"127.0.0.1:0\"})\r\n\t_ = srv\r\n}\r\n"
	testPath := filepath.Join(projectDir, "internal", "interfaces", "grpc", "grpc_test.go")
	if err := os.WriteFile(testPath, []byte(testFile), 0o644); err != nil {
		t.Fatal(err)
	}

	changes, err := PlanUpgrade(t.Context(), projectDir)
	if err != nil {
		t.Fatalf("PlanUpgrade failed: %v", err)
	}
	rep, ok := changes.files["internal/interfaces/grpc/grpc_test.go"]
	if !ok {
		t.Fatal("expected internal/interfaces/grpc/grpc_test.go in upgrade ChangeSet")
	}
	after := string(rep.After.Data)
	if !strings.Contains(after, "\r\n") {
		t.Fatalf("expected CRLF endings preserved in grpc_test.go:\n%q", after)
	}
	if strings.Contains(after, "rpc/config") || strings.Contains(after, "NewLocalServer") {
		t.Fatalf("expected legacy rpc/config and NewLocalServer removed:\n%s", after)
	}
	if !strings.Contains(after, `rpc.NewServer(rpc.WithAddress("127.0.0.1:0"))`) {
		t.Fatalf("expected rpc.NewServer(rpc.WithAddress(...)) in migrated grpc_test.go:\n%s", after)
	}
}
