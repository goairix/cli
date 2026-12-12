package scaffold

import (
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
