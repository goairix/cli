package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectModuleSet(t *testing.T) {
	t.Run("appends to existing ModulesSet", func(t *testing.T) {
		src := []byte(`package di

import (
	"github.com/google/wire"

	"example.com/app/internal/di/modules"
)

// ModulesSet 汇总各业务模块的 Wire provider set。
var ModulesSet = wire.NewSet(
	modules.HelloModuleSet,
)
`)
		out, changed, err := injectModuleSet(src, "modules", "UserModuleSet")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		got := string(out)
		if !strings.Contains(got, "modules.HelloModuleSet,") || !strings.Contains(got, "modules.UserModuleSet,") {
			t.Fatalf("unexpected output:\n%s", got)
		}
		// Idempotent when called a second time.
		_, changed2, err := injectModuleSet(out, "modules", "UserModuleSet")
		if err != nil || changed2 {
			t.Fatalf("expected idempotent second call: changed=%v err=%v", changed2, err)
		}
	})

	t.Run("empty wire.NewSet", func(t *testing.T) {
		src := []byte("package di\n\nimport \"github.com/google/wire\"\n\nvar ModulesSet = wire.NewSet()\n")
		out, changed, err := injectModuleSet(src, "modules", "OrderModuleSet")
		if err != nil || !changed || !strings.Contains(string(out), "modules.OrderModuleSet,") {
			t.Fatalf("changed=%v err=%v out=%s", changed, err, out)
		}
	})

	t.Run("gracefully skips custom module.go", func(t *testing.T) {
		src := []byte("package di\n\nvar Custom = 1\n")
		_, changed, err := injectModuleSet(src, "modules", "OrderModuleSet")
		if err != nil || changed {
			t.Fatalf("expected graceful skip, got changed=%v err=%v", changed, err)
		}
	})
}

func TestPlanModuleRepositoryGeneration(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	writeFixture := func(components []string) string {
		p, err := NewProject(pack, "shop", "example.com/shop", components)
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for _, name := range []string{"go.mod", ".goairix.yaml"} {
			if err := os.WriteFile(filepath.Join(dir, name), files[name].Data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	t.Run("auto-generates SQL repository and entity when database component is present", func(t *testing.T) {
		dir := writeFixture([]string{"http", "database"})
		cs, err := PlanModule(t.Context(), dir, "order")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"internal/domain/order/repository/order.go",
			"internal/infrastructure/persistence/entity/order/order.go",
			"internal/infrastructure/persistence/repository/order/order.go",
		} {
			if _, ok := cs.files[want]; !ok {
				t.Fatalf("missing expected generated file %s (got %v)", want, cs.Paths())
			}
		}
		repoSrc := string(cs.files["internal/infrastructure/persistence/repository/order/order.go"].After.Data)
		if !strings.Contains(repoSrc, "transactions.TransactionManager") {
			t.Fatalf("SQL repo missing TransactionManager:\n%s", repoSrc)
		}
		diSrc := string(cs.files["internal/di/modules/order.go"].After.Data)
		if !strings.Contains(diSrc, "repoImpl.NewOrderRepository") {
			t.Fatalf("DI module set missing repoImpl.NewOrderRepository:\n%s", diSrc)
		}
		domSrc := string(cs.files["internal/domain/order/service/order.go"].After.Data)
		if !strings.Contains(domSrc, "func NewOrderDomainService(repo repository.OrderRepository)") {
			t.Fatalf("domain service should auto-inject OrderRepository:\n%s", domSrc)
		}
	})

	t.Run("with-repo generates in-memory stub without database component", func(t *testing.T) {
		dir := writeFixture([]string{"http"})
		cs, err := PlanModuleWithOptions(t.Context(), dir, "order", ModuleOptions{WithRepo: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cs.files["internal/domain/order/repository/order.go"]; !ok {
			t.Fatalf("missing domain repository interface")
		}
		if _, ok := cs.files["internal/infrastructure/persistence/entity/order/order.go"]; ok {
			t.Fatalf("should not generate SQL entity without database component")
		}
		repoSrc := string(cs.files["internal/infrastructure/persistence/repository/order/order.go"].After.Data)
		if strings.Contains(repoSrc, "TransactionManager") || !strings.Contains(repoSrc, "func NewOrderRepository() repository.OrderRepository") {
			t.Fatalf("unexpected in-memory repo:\n%s", repoSrc)
		}
	})

	t.Run("formats providers imports with wire separated from local module", func(t *testing.T) {
		dir := writeFixture([]string{"http", "database"})
		cs, err := PlanModule(t.Context(), dir, "bookmark")
		if err != nil {
			t.Fatal(err)
		}
		diSrc := string(cs.files["internal/di/modules/bookmark.go"].After.Data)
		if !strings.Contains(diSrc, "\"github.com/google/wire\"\n\n\t") {
			t.Fatalf("expected blank line separating github.com/google/wire from local imports:\n%s", diSrc)
		}
	})

	t.Run("grpc-server module generates RegisterMetadata boilerplate", func(t *testing.T) {
		dir := writeFixture([]string{"grpc-server"})
		cs, err := PlanModule(t.Context(), dir, "product")
		if err != nil {
			t.Fatal(err)
		}
		grpcSrc := string(cs.files["internal/interfaces/grpc/service/product.go"].After.Data)
		for _, want := range []string{
			"metadata.UnimplementedServiceRegister",
			`ServiceName: cfg.App.Name + ".ProductService"`,
			"func (s *ProductService) RegisterMetadata() metadata.ServiceRegisterMetadata",
		} {
			if !strings.Contains(grpcSrc, want) {
				t.Fatalf("gRPC module adapter missing %q:\n%s", want, grpcSrc)
			}
		}
	})

	t.Run("rendered config.yaml trims excess blank lines and defaults database name", func(t *testing.T) {
		p, err := NewProject(pack, "bookmark-api", "example.com/bookmark-api", []string{"http", "health", "database"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		cfg := string(files["configs/config.yaml"].Data)
		if strings.HasPrefix(cfg, "\n") {
			t.Fatalf("config.yaml has leading blank line:\n%q", cfg[:40])
		}
		if strings.Contains(cfg, "\n\n\n") {
			t.Fatalf("config.yaml has consecutive blank lines:\n%s", cfg)
		}
		if !strings.Contains(cfg, "  database: bookmark_api\n") {
			t.Fatalf("config.yaml missing default database name bookmark_api:\n%s", cfg)
		}
	})
}
