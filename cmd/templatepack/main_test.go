package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestTemplatePackRun(t *testing.T) {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "goairix-templates.zip")

	// First write with matching tag succeeds.
	if err := run(out, pack.Version); err != nil {
		t.Fatalf("run with matching tag: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty zip at %s: %v", out, err)
	}

	// Re-running on identical existing file is idempotent.
	if err := run(out, pack.Version); err != nil {
		t.Fatalf("idempotent re-run failed: %v", err)
	}

	// Mismatched tag must fail.
	if err := run(out, "v0.0.0"); err == nil || !strings.Contains(err.Error(), "disagrees") {
		t.Fatalf("expected tag mismatch error, got %v", err)
	}

	// Corrupted existing file must fail instead of silently overwriting.
	if err := os.WriteFile(out, []byte("corrupted"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(out, pack.Version); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("expected existing file mismatch error, got %v", err)
	}
}
