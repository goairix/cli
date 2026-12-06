//go:build linux || darwin

package integration

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInteractiveTerminal(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("the pseudo-terminal test requires python3")
	}
	script, err := filepath.Abs("testdata/terminal.py")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "goairix")
	runAt(t, "../..", "go", "build", "-o", binary, "./cmd/goairix")
	runAt(t, t.TempDir(), python, script, binary)
}
