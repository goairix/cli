package services_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateRejectsChecksumConflict(t *testing.T) {
	dir := t.TempDir()
	tools := filepath.Join(dir, "scripts", "tools")
	if err := os.MkdirAll(tools, 0755); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../internal/scaffold/templates/base/scripts/tools/generate.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tools, "generate.sh")
	if err = os.WriteFile(path, script, 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(tools, "modules.sum"), []byte("example.org/a v1.0.0 h1:trusted\n"), 0644); err != nil {
		t.Fatal(err)
	}
	old := "example.org/a v1.0.0 h1:changed\n"
	sum := filepath.Join(dir, "go.sum")
	if err = os.WriteFile(sum, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(path, "wire").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "checksum conflict for example.org/a v1.0.0") {
		t.Fatalf("expected mismatch: %s, %v", out, err)
	}
	after, err := os.ReadFile(sum)
	if err != nil || string(after) != old {
		t.Fatalf("go.sum changed: %q %v", after, err)
	}
}
