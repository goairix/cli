package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestRunWorkspaceDepsSyncAndUpgrade(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := Init(base, Manifest{SchemaVersion: CurrentSchemaVersion, Name: "ws"}); err != nil {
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
		for rel, f := range files {
			full := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/ws/"+alias+"\n\ngo 1.26.11\n\nrequire github.com/goairix/config "+cfgVer+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := AddService(t.Context(), root, alias, alias, false); err != nil {
			t.Fatal(err)
		}
	}
	mkSvc("alpha", "v0.1.0")
	mkSvc("beta", "v0.3.2")

	// Dry-run deps sync should detect alpha drift without editing go.mod.
	var buf bytes.Buffer
	updates, err := RunWorkspaceDepsSync(t.Context(), root, DepsSyncOptions{DryRun: true, NoTidy: true}, locale.Chinese, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].Alias != "alpha" || updates[0].ToVer != "v0.3.2" {
		t.Fatalf("unexpected dry-run updates: %+v", updates)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "alpha", "go.mod")); !strings.Contains(string(b), "v0.1.0") {
		t.Fatal("dry-run modified alpha/go.mod")
	}

	// Real deps sync (with NoTidy for offline test) should bump alpha to v0.3.2.
	buf.Reset()
	updates, err = RunWorkspaceDepsSync(t.Context(), root, DepsSyncOptions{NoTidy: true}, locale.Chinese, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 {
		t.Fatalf("expected 1 applied update, got %+v", updates)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "alpha", "go.mod")); !strings.Contains(string(b), "v0.3.2") {
		t.Fatalf("alpha/go.mod was not updated:\n%s", string(b))
	}

	// Second run must report already aligned.
	buf.Reset()
	updates, err = RunWorkspaceDepsSync(t.Context(), root, DepsSyncOptions{NoTidy: true}, locale.English, &buf)
	if err != nil || len(updates) != 0 || !strings.Contains(buf.String(), "aligned") {
		t.Fatalf("expected aligned second run: updates=%v err=%v out=%s", updates, err, buf.String())
	}

	// Workspace upgrade dry-run on freshly rendered services should report up to date.
	buf.Reset()
	if err := RunWorkspaceUpgrade(t.Context(), root, nil, true, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "2 up to date") {
		t.Fatalf("expected 2 up to date, got:\n%s", buf.String())
	}
}
