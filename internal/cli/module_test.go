package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// moduleFixture writes a real project record and its Go module without starting any services.
func moduleFixture(t *testing.T, components ...string) string {
	t.Helper()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "sample", "example.org/projects/sample/v2", components)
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

func TestModulePreviewFollowsInboundComponents(t *testing.T) {
	for _, tc := range []struct {
		component  string
		interfaces []string
	}{
		{"gateway", []string{"http"}}, {"grpc-server", []string{"grpc"}}, {"websocket", []string{"websocket"}}, {"mq", nil}, {"health", nil},
	} {
		t.Run(tc.component, func(t *testing.T) {
			root := moduleFixture(t, tc.component, "grpc-client")
			var out bytes.Buffer
			err := Run(t.Context(), root, []string{"module", "add", "user", "--dry-run"}, nil, &out, false)
			if err != nil {
				t.Fatal(err)
			}
			files := strings.Fields(out.String())
			for _, name := range []string{"internal/domain/user/model/user.go", "internal/domain/user/service/user.go", "internal/application/user/service/user.go", "internal/di/modules/user.go"} {
				if !strings.Contains(out.String(), name+"\n") {
					t.Errorf("missing %s in %s", name, out.String())
				}
			}
			if slices.Contains(files, "internal/application/user/event/handler/handler.go") != (tc.component == "mq") {
				t.Errorf("unexpected application event handler selection: %v", files)
			}
			for _, protocol := range []string{"http", "grpc", "websocket", "event"} {
				got := slices.ContainsFunc(files, func(file string) bool { return strings.HasPrefix(file, "internal/interfaces/"+protocol+"/") })
				want := slices.Contains(tc.interfaces, protocol)
				if got != want {
					t.Errorf("protocol %s: got %t, want %t", protocol, got, want)
				}
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 2 {
				t.Fatalf("preview wrote files: %v %v", entries, err)
			}
		})
	}
}

func TestModuleConflictsPreserveExistingCode(t *testing.T) {
	root := moduleFixture(t, "http")
	dir := filepath.Join(root, "internal/domain/user")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "local.go")
	const original = "package user\n"
	if err := os.WriteFile(file, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"user", "../outside", "type", "main", "internal", "bad/name", "_hidden"} {
		err := Run(t.Context(), root, []string{"module", "add", name}, nil, &bytes.Buffer{}, false)
		if err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != original {
		t.Fatalf("local code changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/application")); !os.IsNotExist(err) {
		t.Fatal("partially wrote module")
	}
}

func TestModuleRejectsLinkedDirectory(t *testing.T) {
	root := moduleFixture(t, "http")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "internal")); err != nil {
		t.Fatal(err)
	}
	err := Run(t.Context(), root, []string{"module", "add", "user"}, nil, &bytes.Buffer{}, false)
	if err == nil {
		t.Fatal("accepted a linked parent")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside directory changed: %v %v", entries, err)
	}
}

func TestModuleAddAutoWiresModulesSet(t *testing.T) {
	root := moduleFixture(t, "http")
	diModule := filepath.Join(root, "internal/di/module.go")
	if err := os.MkdirAll(filepath.Dir(diModule), 0755); err != nil {
		t.Fatal(err)
	}
	const initial = `package di

import (
	"github.com/google/wire"

	"example.org/projects/sample/v2/internal/di/modules"
)

var ModulesSet = wire.NewSet(
	modules.HelloModuleSet,
)
`
	if err := os.WriteFile(diModule, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), root, []string{"module", "add", "orders", "--dry-run", "--no-wire"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "internal/di/module.go") {
		t.Fatalf("expected internal/di/module.go in preview output:\n%s", out.String())
	}
	if got, err := os.ReadFile(diModule); err != nil || string(got) != initial {
		t.Fatalf("dry-run modified internal/di/module.go: %v", err)
	}
	if strings.Contains(out.String(), "Next steps") {
		t.Fatalf("dry-run should not print Next steps:\n%s", out.String())
	}
}

func TestModuleAddPrintsNextStepsChecklist(t *testing.T) {
	paths := []string{
		"internal/domain/product/model/product.go",
		"internal/interfaces/http/handler/product/product.go",
		"internal/interfaces/grpc/service/product.go",
		"internal/infrastructure/persistence/entity/product/product.go",
	}
	var enBuf bytes.Buffer
	if err := writeModuleNextSteps(&enBuf, locale.English, "product", paths); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Next steps",
		"internal/interfaces/http/register.go",
		"internal/interfaces/grpc/grpc.go",
		"RegisterMetadata()",
		"internal/infrastructure/migration/migration.go",
	} {
		if !strings.Contains(enBuf.String(), want) {
			t.Fatalf("English next steps missing %q:\n%s", want, enBuf.String())
		}
	}

	var zhBuf bytes.Buffer
	if err := writeModuleNextSteps(&zhBuf, locale.Chinese, "product", paths); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(zhBuf.String(), "下一步") || !strings.Contains(zhBuf.String(), "RegisterMetadata()") {
		t.Fatalf("Chinese next steps unexpected:\n%s", zhBuf.String())
	}

	var emptyBuf bytes.Buffer
	if err := writeModuleNextSteps(&emptyBuf, locale.English, "product", []string{"internal/domain/product/model/product.go"}); err != nil {
		t.Fatal(err)
	}
	if emptyBuf.Len() != 0 {
		t.Fatalf("expected no next steps for domain-only module, got:\n%s", emptyBuf.String())
	}
}
