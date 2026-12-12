package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillInstallInExistingDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "existing")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const relative = ".agents/skills/goairix-cli/SKILL.md"
	install := func(cwd string, args ...string) error {
		t.Helper()
		return Run(t.Context(), cwd, append([]string{"skill", "install"}, args...), nil, &bytes.Buffer{}, false)
	}
	if err := install(root, "--dir", "existing"); err != nil {
		t.Fatal(err)
	}
	if err := install(dir); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, relative))
	if err != nil || !bytes.Contains(body, []byte("name: goairix-cli\n")) {
		t.Fatalf("invalid installed skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, relative), []byte("team guide"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(dir); err == nil {
		t.Fatal("expected a conflict for the edited skill")
	}
	if got, err := os.ReadFile(filepath.Join(dir, relative)); err != nil || string(got) != "team guide" {
		t.Fatalf("overwrote team guide: %v", err)
	}
	if err := install(dir, "--update"); err != nil {
		t.Fatalf("skill install --update failed: %v", err)
	}
	if updated, err := os.ReadFile(filepath.Join(dir, relative)); err != nil || !bytes.Contains(updated, []byte("name: goairix-cli\n")) {
		t.Fatalf("--update did not replace skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote outside the selected project", err)
	}
}

func TestSkillInstallRejectsEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"skill", "install", "--dir="}, {"--lang=zh", "skill", "install", "--dir", ""}} {
		err := Run(t.Context(), root, args, nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "--dir") {
			t.Errorf("expected an error identifying --dir, got %v", err)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("empty --dir changed the working directory: %v (%v)", entries, err)
	}
}

func TestSkillConcurrentInstall(t *testing.T) {
	root := t.TempDir()
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			results <- Run(t.Context(), root, []string{"skill", "install"}, nil, &bytes.Buffer{}, false)
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
}

func TestSkillInstallRefusesLinkedSkillsDirectory(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".agents")); err != nil {
		t.Fatal(err)
	}
	err := Run(t.Context(), root, []string{"skill", "install"}, nil, &bytes.Buffer{}, false)
	if err == nil || !strings.Contains(err.Error(), ".agents") {
		t.Fatalf("expected a path error, got %v", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote through link", entries, err)
	}
}
