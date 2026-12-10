package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestVersionJSON(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), t.TempDir(), []string{"version", "--json"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		CLIVersion string                `json:"cli_version"`
		Template   scaffold.TemplateLock `json:"template"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if payload.CLIVersion != scaffold.Version || payload.Template.Version == "" || len(payload.Template.SHA256) != 64 {
		t.Fatalf("unexpected version json payload: %+v", payload)
	}
}

func TestStackPlanAndStatusJSON(t *testing.T) {
	root := t.TempDir()
	const manifest = `schemaVersion: 1
name: shop
backends:
  shared:
    driver: etcd
    mode: managed
    members: 1
configCenter:
  backend: shared
  keyPrefix: /shop/config
gateway:
  mode: managed
  listen: "127.0.0.1:18080"
  configFrom: {type: file}
  discovery: static
`
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}

	var planOut bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "plan", "--json"}, nil, &planOut, false); err != nil {
		t.Fatalf("stack plan --json: %v", err)
	}
	var planDoc struct {
		Stack           string   `json:"stack"`
		ComposeServices []string `json:"compose_services"`
		Gateway         *struct {
			Mode      string `json:"mode"`
			Discovery string `json:"discovery"`
		} `json:"gateway"`
	}
	if err := json.Unmarshal(planOut.Bytes(), &planDoc); err != nil {
		t.Fatalf("invalid plan json: %v\n%s", err, planOut.String())
	}
	if planDoc.Stack != "shop" || planDoc.Gateway == nil || planDoc.Gateway.Mode != "managed" || len(planDoc.ComposeServices) == 0 {
		t.Fatalf("unexpected plan json: %+v", planDoc)
	}

	bin := t.TempDir()
	dockerScript := `#!/bin/sh
if [ "$1" = "info" ]; then
  printf '%s\n' 'daemon-1'
  exit 0
fi
if [ "$1" = "ps" ] || [ "$1" = "network" ]; then
  exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(dockerScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	var statusOut bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "status", "--json"}, nil, &statusOut, false); err != nil {
		t.Fatalf("stack status --json: %v", err)
	}
	var statusDoc struct {
		Project string `json:"project"`
		Stage   string `json:"stage"`
		Report  string `json:"report"`
	}
	if err := json.Unmarshal(statusOut.Bytes(), &statusDoc); err != nil {
		t.Fatalf("invalid status json: %v\n%s", err, statusOut.String())
	}
	if statusDoc.Project != "goairix-shop" || statusDoc.Stage != "not applied" || statusDoc.Report == "" {
		t.Fatalf("unexpected status json: %+v", statusDoc)
	}
}
