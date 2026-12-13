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
		GoVersion  string                `json:"go_version"`
		Template   scaffold.TemplateLock `json:"template"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if payload.CLIVersion != scaffold.Version || payload.GoVersion == "" || payload.Template.Version == "" || len(payload.Template.SHA256) != 64 {
		t.Fatalf("unexpected version json payload: %+v", payload)
	}
}

func TestStackStatusJSONWithoutDocker(t *testing.T) {
	root := t.TempDir()
	const manifest = `schemaVersion: 2
name: shop
gateway:
  enabled: true
  listen: "127.0.0.1:18080"
  discovery: static
`
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}

	var statusOut bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "status", "--json"}, nil, &statusOut, false); err != nil {
		t.Fatalf("stack status --json: %v", err)
	}
	var statusDoc stack.WorkspaceStatus
	if err := json.Unmarshal(statusOut.Bytes(), &statusDoc); err != nil {
		t.Fatalf("invalid status json: %v\n%s", err, statusOut.String())
	}
	if statusDoc.Name != "shop" || statusDoc.Gateway == nil || statusDoc.Gateway.Listen != "127.0.0.1:18080" || !statusDoc.Gateway.PendingClone {
		t.Fatalf("unexpected status json: %+v", statusDoc)
	}
}
