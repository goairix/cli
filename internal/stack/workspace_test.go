package stack

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestWorkspaceRunTest(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := Init(base, Manifest{SchemaVersion: CurrentSchemaVersion, Name: "ws"}); err != nil {
		t.Fatal(err)
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alpha", "beta"} {
		svcDir := filepath.Join(root, alias)
		p, err := scaffold.NewProject(pack, alias, "example.com/ws/"+alias, []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(svcDir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
		writeTestFile(t, filepath.Join(svcDir, "configs/config.yaml"), "app:\n  name: "+alias+"\nserver:\n  http:\n    enabled: true\n    port: 8080\n")
		writeTestFile(t, filepath.Join(svcDir, "go.mod"), "module example.com/ws/"+alias+"\n\ngo 1.26.11\n")
		writeTestFile(t, filepath.Join(svcDir, "main.go"), "package main\nfunc main() {}\n")
		writeTestFile(t, filepath.Join(svcDir, "main_test.go"), "package main\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n")
		if err := AddService(t.Context(), root, alias, alias, false); err != nil {
			t.Fatal(err)
		}
	}

	var out bytes.Buffer
	if err := WorkspaceRun(t.Context(), root, "test", nil, locale.English, &out); err != nil {
		t.Fatalf("WorkspaceRun test failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "passed for 2 service(s)") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}
