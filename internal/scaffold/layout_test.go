package scaffold

import (
	"go/parser"
	"go/token"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Shared entry points are tracked in app at the commit recorded in the pack.
// Check the DDD dependency direction before running the generated build matrix.
func TestAppLayout(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	choices := slices.Sorted(maps.Keys(pack.Catalog.Components))
	for _, selection := range [][]string{{"http"}, choices} {
		p, err := NewProject(pack, "layout-test", "corp.example/layout/v2", selection)
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"main.go", "cmd/app/app.go", "configs/config.yaml", "internal/di/app.go", "internal/di/components.go", "internal/di/entries.go", "internal/di/wire.go", "internal/infrastructure/config/config.go", "internal/infrastructure/server/listener.go", "scripts/hooks/pre-commit", "scripts/hooks/commit-msg", "scripts/install-hooks.sh", "AGENTS.md", "Makefile"} {
			if _, ok := files[name]; !ok {
				t.Errorf("missing shared entry point %s", name)
			}
		}
		for name, file := range files {
			inner := strings.HasPrefix(name, "internal/domain/") || strings.HasPrefix(name, "internal/application/")
			if !inner || path.Ext(name) != ".go" {
				continue
			}
			if !strings.HasPrefix(name, "internal/domain/hello/") && !strings.HasPrefix(name, "internal/application/hello/") {
				t.Errorf("unexpected business module %s", name)
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, file.Data, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range f.Imports {
				imp, err := strconv.Unquote(i.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(imp, "/")
				if !strings.Contains(first, ".") || strings.HasPrefix(imp, p.Module+"/internal/domain/") {
					continue
				}
				if strings.HasPrefix(name, "internal/application/") && strings.HasPrefix(imp, p.Module+"/internal/application/") {
					continue
				}
				t.Errorf("%s imports outer dependency %s", name, imp)
			}
		}
	}
}
