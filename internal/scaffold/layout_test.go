package scaffold

import (
	"bytes"
	"go/ast"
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
		// The path inventory covers the framework. Exercise the replacement business paths
		// separately so a flat Hello package cannot silently bypass app's layers.
		for _, name := range []string{
			"internal/di/modules/hello.go", "internal/di/wire.go",
			"internal/interfaces/http/register.go", "internal/interfaces/http/router/router.go",
			"internal/interfaces/http/handler/hello/hello.go", "internal/domain/hello/repository/hello.go",
			"internal/domain/hello/service/hello.go", "internal/application/hello/service/hello.go",
		} {
			if _, ok := files[name]; !ok {
				t.Errorf("missing Hello entry point %s", name)
			}
		}
		if !p.Has("database") && !p.Has("redis") &&
			!bytes.Contains(files["internal/di/modules/hello.go"].Data, []byte("repository.NewHelloMemoryRepository,")) {
			t.Error("HelloModuleSet must wire the memory repository constructor directly")
		}
		// A downstream Go project depends on these same developer commands.
		targets := map[string]bool{}
		for _, line := range strings.Split(string(files["Makefile"].Data), "\n") {
			if line == "" || line[0] == '\t' || line[0] == '.' {
				continue
			}
			if names, _, ok := strings.Cut(line, ":"); ok {
				for _, n := range strings.Fields(names) {
					targets[n] = true
				}
			}
		}
		for _, cmd := range []string{"run", "init", "wire", "wire-show", "gen-di", "install-hooks", "test", "lint", "clean", "clean-ide"} {
			if !targets[cmd] {
				t.Errorf("missing make target %s", cmd)
			}
		}
		for _, cmd := range []string{"proto", "proto-gen", "proto-lint", "proto-format", "proto-breaking", "proto-clean"} {
			if targets[cmd] != p.Has("grpc-server") {
				t.Errorf("incorrect component selection for make %s", cmd)
			}
		}
		var injectors []string
		for name, file := range files {
			if path.Ext(name) == ".go" && bytes.HasPrefix(file.Data, []byte("//go:build wireinject")) {
				src, err := parser.ParseFile(token.NewFileSet(), name, file.Data, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, decl := range src.Decls {
					if fn, ok := decl.(*ast.FuncDecl); ok {
						injectors = append(injectors, name+"#"+fn.Name.Name)
					}
				}
			}
			inner := strings.HasPrefix(name, "internal/domain/") || strings.HasPrefix(name, "internal/application/")
			if !inner || path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
				continue
			}
			if !strings.HasPrefix(name, "internal/domain/hello/") && !strings.HasPrefix(name, "internal/application/hello/") && !strings.HasPrefix(name, "internal/domain/shared/") {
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
		if !slices.Equal(injectors, []string{"internal/di/wire.go#initApp"}) {
			t.Errorf("expected app's single Wire injector, got %v", injectors)
		}
	}
}
