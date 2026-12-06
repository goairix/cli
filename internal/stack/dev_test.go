package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevComposePreservesOtherServices(t *testing.T) {
	r := runtimeState{dir: t.TempDir()}
	path := filepath.Join(r.dir, "compose.yaml")
	const original = "name: dev\nservices:\n  web: {image: old}\n  other: {environment: {LITERAL: '$${HOME}', SECRET: '${PASS:?}'}}\nnetworks: {default: {external: true}}\n"
	writeTestFile(t, path, original)
	doc, err := r.devCompose("web")
	if err != nil {
		t.Fatal(err)
	}
	doc.Services["web"] = map[string]any{"image": "new", "command": []string{"$HOME"}}
	if err := r.writeCompose(doc); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image: new", "$$HOME", "$${HOME}", "${PASS:?}", "external: true"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("lost %q: %s", want, got)
		}
	}
}

func TestDevRejectsReplacedNetwork(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s' '\"actual\" {}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	r := runtimeState{Networks: map[string]string{"default": "actual", "edge": "old"}}
	doc := composeFile{Networks: map[string]any{"default": map[string]any{"name": "private"}, "edge": map[string]any{"name": "public"}}}
	if err := r.checkDevNetworks(t.Context(), &doc); err == nil {
		t.Fatal("accepted replacement network")
	}
	r.Networks["edge"] = "actual"
	if err := r.checkDevNetworks(t.Context(), &doc); err != nil {
		t.Fatal(err)
	}
}
