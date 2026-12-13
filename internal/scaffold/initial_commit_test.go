package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateInitialCommit(t *testing.T) {
	t.Run("with identity creates clean initial commit", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("/.goairix.local.mk\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, localToolchainFile), []byte("GO_ROOT := /tmp/go\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := goSDK("").run(t.Context(), dir, "git", "init", "-b", "main"); err != nil {
			t.Fatal(err)
		}

		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_AUTHOR_NAME", "Tester")
		t.Setenv("GIT_AUTHOR_EMAIL", "tester@example.org")
		t.Setenv("GIT_COMMITTER_NAME", "Tester")
		t.Setenv("GIT_COMMITTER_EMAIL", "tester@example.org")

		createInitialCommit(t.Context(), dir, goSDK(""), Project{Name: "billing"})

		status, err := exec.CommandContext(t.Context(), "git", "-C", dir, "status", "--porcelain").Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(status)) != "" {
			t.Fatalf("expected clean working tree, got:\n%s", string(status))
		}
		subj, err := exec.CommandContext(t.Context(), "git", "-C", dir, "log", "-1", "--format=%s").Output()
		if err != nil {
			t.Fatal(err)
		}
		want := "chore(init): initialize billing service"
		if strings.TrimSpace(string(subj)) != want {
			t.Fatalf("commit subject = %q, want %q", strings.TrimSpace(string(subj)), want)
		}
		tracked, err := exec.CommandContext(t.Context(), "git", "-C", dir, "ls-files").Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(tracked), localToolchainFile) {
			t.Fatalf("%s must not be tracked in initial commit", localToolchainFile)
		}
	})

	t.Run("without identity skips commit gracefully", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := goSDK("").run(t.Context(), dir, "git", "init", "-b", "main"); err != nil {
			t.Fatal(err)
		}

		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_AUTHOR_NAME", "")
		t.Setenv("GIT_AUTHOR_EMAIL", "")
		t.Setenv("GIT_COMMITTER_NAME", "")
		t.Setenv("GIT_COMMITTER_EMAIL", "")
		t.Setenv("EMAIL", "")

		createInitialCommit(t.Context(), dir, goSDK(""), Project{Name: "billing"})

		// No commit should exist, and nothing should be left staged.
		if err := exec.CommandContext(t.Context(), "git", "-C", dir, "rev-parse", "--verify", "HEAD").Run(); err == nil {
			t.Fatalf("expected no HEAD commit when git identity is absent")
		}
		cached, err := exec.CommandContext(t.Context(), "git", "-C", dir, "diff", "--cached", "--name-only").Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(cached)) != "" {
			t.Fatalf("expected empty index when skipped, got:\n%s", string(cached))
		}
	})
}
