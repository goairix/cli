package scaffold

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the resolver from a released pack, including the Go binary's actual
// lookup through PATH (the same mechanism Buf uses to run its plugins).
func TestWindowsLockedResolver(t *testing.T) {
	pack, err := readPack(legacy030Archive, TemplateLock{SHA256: legacy030Digest})
	if err != nil {
		t.Fatal(err)
	}
	original, err := fs.ReadFile(pack.FS, "tooling/resolve.sh")
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := compatibleResolver(original)
	if err != nil {
		t.Fatal(err)
	}
	custom, err := compatibleResolver([]byte("custom"))
	if err != nil || bytes.Equal(original, resolver) || !bytes.Equal(custom, []byte("custom")) {
		t.Fatal("expected a compatibility adapter only for known released resolvers")
	}
	dir := filepath.Join(t.TempDir(), "生成 工具")
	t.Setenv("GOAIRIX_TOOL_CACHE", filepath.Join(t.TempDir(), "工具 缓存"))
	writeFixture(t, dir, "resolve.sh", resolver, 0755)
	publish, err := fs.ReadFile(pack.FS, "tooling/publish.go.raw")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, "publish.go", publish, 0644)
	writeFixture(t, dir, "versions.lock", []byte("demo example.org/demo v1.0.0 graph .\n"), 0644)
	writeFixture(t, dir, "source/go.mod", []byte("module example.org/demo\n\ngo 1.26.11\n"), 0644)
	writeFixture(t, dir, "source/go.sum", nil, 0644)
	writeFixture(t, dir, "source/main.go", []byte("package main\nfunc main() {}\n"), 0644)
	writeFixture(t, dir, "generate.sh", []byte(`#!/bin/sh
set -eu
binary=$(./resolve.sh demo)
test "${binary##*/}" = demo.exe
PATH="$(dirname "$binary"):$PATH" demo
test "$(./resolve.sh demo)" = "$binary"
printf x >> "$binary"
if ./resolve.sh demo; then exit 1; fi
`), 0755)
	if err := goSDK("").script(t.Context(), dir, filepath.Join(dir, "generate.sh")); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsJournalPathsAndModes(t *testing.T) {
	for _, p := range []string{`internal\..\.git\config`, "settings:extra", "con"} {
		if projectFilePath(p) {
			t.Errorf("accepted invalid journal path %q", p)
		}
	}
	file := filepath.Join(t.TempDir(), "mode")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []fs.FileMode{0600, 0755, 0444} {
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != diskMode(mode) {
			t.Fatalf("stat reports %o for requested mode %o", info.Mode().Perm(), mode)
		}
	}
}
