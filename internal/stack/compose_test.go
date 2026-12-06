package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackCompose(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/a\ngo 1.26.11\nreplace example.com/b => ../private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalModules(dir); err == nil {
		t.Fatal("accepted replace outside build context")
	}
	if err := os.Mkdir(filepath.Join(dir, "api"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/a\ngo 1.26.11\nreplace example.com/b => ./api\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalModules(dir); err != nil {
		t.Fatal(err)
	}
	cfg := []byte("password: secret\n")
	path, err := immutableConfig(dir, "a", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(path, "secret") {
		t.Fatal("credential in file name")
	}
	again, err := immutableConfig(dir, "a", []byte("changed"))
	if err != nil || again == path {
		t.Fatalf("updating config would change running mount: %s, %v", again, err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(cfg) {
		t.Fatal("previous config changed")
	}
}

func TestCustomBuildRecipe(t *testing.T) {
	src := []byte("FROM golang:1.26.11 AS build\nRUN go version\nFROM build AS copy\nFROM scratch\nCOPY --from=copy /app /app\n")
	expected := "golang@sha256:" + strings.Repeat("a", 64)
	got, err := pinRecipe(src, func(ref string) (string, error) {
		if ref != "golang:1.26.11" {
			t.Fatalf("unexpected image %s", ref)
		}
		return expected, nil
	})
	if err != nil || !strings.Contains(string(got), "FROM "+expected+" AS build") || !strings.Contains(string(got), "FROM build AS copy") {
		t.Fatalf("%s %v", got, err)
	}
}
