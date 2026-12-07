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

// Exercise native Tab bindings rather than calling either shell's completion function directly.
func TestShellTabCompletion(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("the pseudo-terminal test requires python3")
	}
	script, err := filepath.Abs("testdata/completion.py")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "goairix")
	runAt(t, "../..", "go", "build", "-o", binary, "./cmd/goairix")
	for _, shell := range []string{"zsh", "bash"} {
		t.Run(shell, func(t *testing.T) {
			path, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s is not installed", shell)
			}
			runAt(t, t.TempDir(), python, script, path, binary)
		})
	}
}
