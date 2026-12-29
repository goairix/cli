package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestUpgradeCLIYesFlagValidationAndConfirmation(t *testing.T) {
	// 1. Invalid boolean values for --yes and -y must fail with clear errors on both upgrade commands.
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"upgrade --yes=maybe", []string{"upgrade", "--yes=maybe"}, "--yes"},
		{"upgrade -y=maybe", []string{"upgrade", "-y=maybe"}, "-y"},
		{"stack upgrade --yes=maybe", []string{"stack", "upgrade", "--yes=maybe"}, "--yes"},
		{"stack upgrade -y=maybe", []string{"stack", "upgrade", "-y=maybe"}, "-y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(t.Context(), dir, tc.args, nil, &out, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected invalid boolean error containing %q, got err=%v out=%s", tc.want, err, out.String())
			}
		})
	}

	// 2. Up-to-date project needs no confirmation even in non-TTY mode.
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(t.TempDir(), "demo")
	proj, err := scaffold.NewProject(pack, "demo", "example.com/team/demo", []string{"http", "health"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	for rel, f := range files {
		full := filepath.Join(svcDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}

	var out bytes.Buffer
	if err := Run(t.Context(), svcDir, []string{"upgrade"}, nil, &out, false); err != nil {
		t.Fatalf("up-to-date `goairix upgrade` in non-TTY should succeed without --yes, got: %v", err)
	}
	if !strings.Contains(out.String(), "already on the latest template") {
		t.Fatalf("expected up-to-date notice, got:\n%s", out.String())
	}

	// 3. Outdated v0.3.0 project must require confirmation (interactive prompt or --yes) before applying.
	const legacy030SHA = "2b650b9c2f8c5fbacbe32f497da662fc4e9acae3ed23a34ccdcfc8bebb623081"
	oldPack, err := scaffold.ResolvePack(t.Context(), scaffold.TemplateLock{
		Version:   "v0.3.0",
		SHA256:    legacy030SHA,
		AppCommit: "5893996e1a64852f45ae20b6871c43b9f356f449",
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(t.TempDir(), "legacy")
	legacyProj, err := scaffold.NewProject(oldPack, "legacy", "example.com/team/legacy", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	legacyFiles, err := oldPack.Render(legacyProj)
	if err != nil {
		t.Fatal(err)
	}
	for rel, f := range legacyFiles {
		full := filepath.Join(legacyDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	recordBefore, err := os.ReadFile(filepath.Join(legacyDir, ".goairix.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	// 3a. Non-TTY without --yes must refuse writes after showing pre-flight file list.
	out.Reset()
	err = Run(t.Context(), legacyDir, []string{"upgrade"}, nil, &out, false)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected non-TTY refusal asking for --yes, got err=%v out=%s", err, out.String())
	}
	if !strings.Contains(out.String(), ".goairix.yaml") {
		t.Fatalf("expected pre-flight file list in output before refusal, got:\n%s", out.String())
	}
	recordAfter, _ := os.ReadFile(filepath.Join(legacyDir, ".goairix.yaml"))
	if !bytes.Equal(recordAfter, recordBefore) {
		t.Fatal("non-TTY refusal mutated .goairix.yaml")
	}

	// 3b. Interactive TTY declining ("n") must cancel cleanly with zero mutations.
	out.Reset()
	if err := Run(t.Context(), legacyDir, []string{"upgrade"}, strings.NewReader("n\n"), &out, true); err != nil {
		t.Fatalf("interactive decline returned error: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Upgrade cancelled") {
		t.Fatalf("expected cancel confirmation message, got:\n%s", out.String())
	}
	recordAfter, _ = os.ReadFile(filepath.Join(legacyDir, ".goairix.yaml"))
	if !bytes.Equal(recordAfter, recordBefore) {
		t.Fatal("interactive decline mutated .goairix.yaml")
	}

	// 3c. Interactive TTY pressing bare Enter (default = no/否) in Chinese must also cancel safely.
	out.Reset()
	if err := Run(t.Context(), legacyDir, []string{"--lang=zh", "upgrade"}, strings.NewReader("\n"), &out, true); err != nil {
		t.Fatalf("interactive default Enter returned error: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "已取消升级") {
		t.Fatalf("expected Chinese cancel confirmation message on default Enter, got:\n%s", out.String())
	}
	recordAfter, _ = os.ReadFile(filepath.Join(legacyDir, ".goairix.yaml"))
	if !bytes.Equal(recordAfter, recordBefore) {
		t.Fatal("interactive default Enter mutated .goairix.yaml")
	}
}
