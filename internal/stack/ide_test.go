package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateIDEConfigsVSCodeAndGoLand(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "orders"), "orders", "example.com/shop/orders", []string{"http", "health"})
	writeMinimalGateway(t, filepath.Join(root, "gateway"))

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop",
		Gateway: &Gateway{
			Enabled: true,
			Path:    "./gateway",
			Listen:  "127.0.0.1:8080",
		},
		Services: map[string]Service{
			"orders": {
				Path: "./orders",
				Route: &Route{
					Prefix:      "/api/orders",
					StripPrefix: true,
				},
			},
		},
	}
	rawManifest, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), rawManifest, 0644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate a user VS Code config and a stale GoLand config to verify preservation/cleanup.
	vscodeDir := filepath.Join(root, ".vscode")
	if err := os.MkdirAll(vscodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vscodeDir, "launch.json"), []byte(`{
  // user comment
  "version": "0.2.0",
  "configurations": [
    {"name": "Custom Debug", "type": "go", "request": "launch"},
    {"name": "goairix: stale", "type": "go", "request": "launch"}
  ]
}
`), 0644); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(root, ".run")
	if err := os.MkdirAll(runDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "goairix-stale.run.xml"), []byte("<component/>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "user-custom.run.xml"), []byte("<component/>"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := GenerateIDEConfigs(root, "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Services) != 2 {
		t.Fatalf("expected 2 services (orders + gateway), got %v", res.Services)
	}

	// Verify VS Code launch.json preserved Custom Debug, removed goairix: stale, added orders + gateway.
	launchBytes, err := os.ReadFile(filepath.Join(vscodeDir, "launch.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Configurations []map[string]any `json:"configurations"`
	}
	if err := json.Unmarshal(launchBytes, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Configurations) != 3 {
		t.Fatalf("expected 3 VS Code configs, got %d: %s", len(doc.Configurations), string(launchBytes))
	}
	names := map[string]map[string]any{}
	for _, c := range doc.Configurations {
		names[c["name"].(string)] = c
	}
	if _, ok := names["Custom Debug"]; !ok {
		t.Fatal("user Custom Debug config was not preserved")
	}
	if _, ok := names["goairix: stale"]; ok {
		t.Fatal("stale goairix config was not replaced")
	}
	if got := names["goairix: gateway"]["program"]; got != "${workspaceFolder}/gateway/cmd/gateway" {
		t.Fatalf("gateway program = %v, want ${workspaceFolder}/gateway/cmd/gateway", got)
	}
	if got := names["goairix: orders"]["cwd"]; got != "${workspaceFolder}/orders" {
		t.Fatalf("orders cwd = %v, want ${workspaceFolder}/orders", got)
	}

	// Verify GoLand XML files: orders + gateway created, stale removed, user-custom preserved.
	for _, f := range []string{"goairix-orders.run.xml", "goairix-gateway.run.xml", "user-custom.run.xml"} {
		if _, err := os.Stat(filepath.Join(runDir, f)); err != nil {
			t.Fatalf("expected %s to exist: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(runDir, "goairix-stale.run.xml")); !os.IsNotExist(err) {
		t.Fatal("stale GoLand run config should have been removed")
	}
	gwXML, err := os.ReadFile(filepath.Join(runDir, "goairix-gateway.run.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gwXML), `$PROJECT_DIR$/gateway/cmd/gateway`) {
		t.Fatalf("gateway XML missing cmd/gateway directory:\n%s", string(gwXML))
	}
	gi, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".run/", ".vscode/launch.json"} {
		if !strings.Contains(string(gi), want) {
			t.Errorf(".gitignore missing %q:\n%s", want, string(gi))
		}
	}
}

func writeMinimalService(t *testing.T, dir, name, mod string, components []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+mod+"\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	compYAML := ""
	for _, c := range components {
		compYAML += "  - " + c + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, ".goairix.yaml"), []byte("schema_version: 1\ncli_version: v0.11.1\nname: "+name+"\nmodule: "+mod+"\ncomponents:\n"+compYAML+"template:\n  version: v0.11.1\n  sha256: "+strings.Repeat("a", 64)+"\n  app_commit: e722f190affc12083804279be51495ef882a0108\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "configs", "config.yaml"), []byte("app:\n  name: "+name+"\nhttp:\n  addr: 127.0.0.1:8080\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

func writeMinimalGateway(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "gateway"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/goairix/gateway\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gateway.yaml"), []byte("server:\n  listen: 127.0.0.1:8080\n"), 0644); err != nil {
		t.Fatal(err)
	}
}
