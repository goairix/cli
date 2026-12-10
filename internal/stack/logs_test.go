package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackLogs(t *testing.T) {
	root := t.TempDir()
	manifest := `schemaVersion: 1
name: shop
gateway:
  mode: managed
  listen: "127.0.0.1:18080"
  configFrom: {type: file}
  discovery: static
services:
  catalog:
    path: ./catalog
`
	if err := os.WriteFile(filepath.Join(root, ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	argsFile := filepath.Join(bin, "docker.args")
	script := `#!/bin/sh
echo "$@" >> "` + argsFile + `"
if [ "$1" = "container" ] && [ "$2" = "inspect" ]; then
  if [ "$5" = "goairix-shop-catalog" ]; then
    echo '"cid-catalog" {} "running"'
    exit 0
  fi
  echo "Error: No such container: $5" >&2
  exit 1
fi
if [ "$1" = "logs" ]; then
  echo "catalog started"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	var out bytes.Buffer
	err := Logs(t.Context(), root, "catalog", LogOptions{Follow: true, Timestamps: true, Tail: "50", Since: "5m"}, &out, &out)
	if err != nil {
		t.Fatalf("Logs catalog: %v", err)
	}
	if !strings.Contains(out.String(), "catalog started") {
		t.Fatalf("unexpected log output: %q", out.String())
	}
	logged, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "logs --follow --timestamps --tail 50 --since 5m cid-catalog") {
		t.Fatalf("unexpected docker logs args:\n%s", logged)
	}

	if err := Logs(t.Context(), root, "gateway", LogOptions{}, &out, &out); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing container error for gateway, got %v", err)
	}
	if err := Logs(t.Context(), root, "unknown", LogOptions{}, &out, &out); err == nil || !strings.Contains(err.Error(), "unknown stack target") {
		t.Fatalf("expected unknown target error, got %v", err)
	}
	if err := Logs(t.Context(), root, "catalog", LogOptions{Tail: "-1"}, &out, &out); err == nil || !strings.Contains(err.Error(), "--tail") {
		t.Fatalf("expected invalid --tail error, got %v", err)
	}
}
