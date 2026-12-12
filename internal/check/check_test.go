package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckDDDDetectsLayerViolations(t *testing.T) {
	dir := t.TempDir()
	const mod = "example.com/team/order"

	// Valid imports across layers.
	writeFile(t, filepath.Join(dir, "internal/domain/order/model/order.go"), `package model
import "context"
var _ context.Context
`)
	writeFile(t, filepath.Join(dir, "internal/application/order/service/order.go"), `package service
import "`+mod+`/internal/domain/order/model"
`)
	writeFile(t, filepath.Join(dir, "internal/interfaces/http/handler/order/order.go"), `package order
import "`+mod+`/internal/application/order/service"
`)

	vs, err := CheckDDD(dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations for clean layout, got: %+v", vs)
	}

	// Introduce 3 violations: domain->gin, domain->infrastructure, interfaces->infrastructure/persistence.
	writeFile(t, filepath.Join(dir, "internal/domain/order/service/bad.go"), `package service
import (
	"github.com/gin-gonic/gin"
	"`+mod+`/internal/infrastructure/persistence/repository/order"
)
`)
	writeFile(t, filepath.Join(dir, "internal/interfaces/http/handler/order/bad.go"), `package order
import "`+mod+`/internal/infrastructure/persistence/repository/order"
`)
	// Test files must be ignored.
	writeFile(t, filepath.Join(dir, "internal/domain/order/service/bad_test.go"), `package service
import "gorm.io/gorm"
`)

	vs, err = CheckDDD(dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 3 {
		t.Fatalf("expected 3 violations, got %d: %+v", len(vs), vs)
	}
}

func TestCheckWorkspaceDetectsDepDriftAndSkillStatus(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := stack.Init(base, stack.Manifest{SchemaVersion: stack.CurrentSchemaVersion, Name: "ws"}); err != nil {
		t.Fatal(err)
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	mkSvc := func(alias, cfgVer string) {
		t.Helper()
		dir := filepath.Join(root, alias)
		p, err := scaffold.NewProject(pack, alias, "example.com/ws/"+alias, []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
		writeFile(t, filepath.Join(dir, "configs/config.yaml"), "app:\n  name: "+alias+"\nserver:\n  http:\n    enabled: true\n    port: 8080\n")
		writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/ws/"+alias+"\n\ngo 1.26.11\n\nrequire github.com/goairix/config "+cfgVer+"\n")
		if err := stack.AddService(t.Context(), root, alias, alias, false); err != nil {
			t.Fatal(err)
		}
	}
	mkSvc("alpha", "v0.1.0")
	mkSvc("beta", "v0.2.0")

	report, err := CheckWorkspace(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Services) != 2 || !report.OK() {
		t.Fatalf("unexpected workspace report: %+v", report)
	}
	if len(report.DepDrifts) != 1 || report.DepDrifts[0].Module != "github.com/goairix/config" {
		t.Fatalf("expected dependency drift on github.com/goairix/config, got %+v", report.DepDrifts)
	}
}
