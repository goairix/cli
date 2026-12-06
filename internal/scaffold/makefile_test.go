package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMakeRunPreparesFresh(t *testing.T) {
	makePath, err := exec.LookPath("make")
	if err != nil {
		t.Skip("make unavailable")
	}
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := NewProject(pack, "greeter", "example.org/greeter", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFixture(t, dir, "Makefile", files["Makefile"].Data, 0644)
	writeFixture(t, dir, ".env.example", []byte("APP_NAME=greeter\n"), 0600)
	writeFixture(t, dir, "wire", []byte("#!/bin/sh\nset -e\ntest \"$*\" = ./internal/di\ntouch wired\n"), 0700)
	writeFixture(t, dir, "fresh", []byte("#!/bin/sh\nset -e\ntest -f wired\ntest \"$*\" = '-c dev-run.conf'\ncp var/tmp/.env observed\n"), 0700)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	checkRun := func(want string) {
		t.Helper()
		run := exec.Command(makePath, "run")
		run.Dir = dir
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("make run: %v\n%s", err, out)
		}
		got, err := os.ReadFile(filepath.Join(dir, "observed"))
		if err != nil || string(got) != want {
			t.Fatalf("Fresh environment = %q, want %q: %v", got, want, err)
		}
	}
	checkRun("APP_NAME=greeter\n")
	writeFixture(t, dir, ".env", []byte("APP_NAME=custom\n"), 0600)
	checkRun("APP_NAME=custom\n")
}
