package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestWizardMatchesFlags(t *testing.T) {
	root := t.TempDir()
	var interactive, scripted bytes.Buffer
	if err := Run(t.Context(), root, []string{"new", "greeter", "--dry-run"}, strings.NewReader("corp.example/demo/v2\n\n"), &interactive, true); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), root, []string{"new", "greeter", "--go-module", "corp.example/demo/v2", "--components", "http", "--dry-run"}, strings.NewReader(""), &scripted, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(interactive.String(), scripted.String()) {
		t.Fatalf("interactive and flags produced different previews")
	}
	if err := Run(t.Context(), root, []string{"new", "greeter", "--dry-run"}, strings.NewReader(""), &scripted, false); err == nil || !strings.Contains(err.Error(), "--components") || !strings.Contains(err.Error(), "--go-module") {
		t.Fatalf("missing non-interactive options: %v", err)
	}
}
