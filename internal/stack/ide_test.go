package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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
		GoProxy:       "https://goproxy.cn,direct",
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

	// Seed a workspace-private Go SDK and explicit stack mode so IDE settings pin GOROOT and GOTOOLCHAIN=local.
	platform := runtime.GOOS + "-" + runtime.GOARCH
	sdkName := minimumGo + "." + platform
	writeTestFile(t, filepath.Join(root, ".go", sdkName, "bin", goExeName()), "stub")
	if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeStack, Version: minimumGo}); err != nil {
		t.Fatal(err)
	}

	// Pre-populate a user VS Code config, VS Code settings, GoLand workspace.xml, and a stale GoLand run config.
	vscodeDir := filepath.Join(root, ".vscode")
	if err := os.MkdirAll(vscodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vscodeDir, "settings.json"), []byte(`{
  // existing user settings
  "editor.tabSize": 4,
  "go.toolsEnvVars": {
    "GOPRIVATE": "example.com"
  }
}
`), 0644); err != nil {
		t.Fatal(err)
	}
	ideaDir := filepath.Join(root, ".idea")
	if err := os.MkdirAll(ideaDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ideaDir, "workspace.xml"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="ChangeListManager">
    <option name="CUSTOM" value="keep" />
  </component>
  <component name="GOROOT" url="file:///old/go1.25.6" />
  <component name="VgoProject">
    <environment>
      <map>
        <entry key="GOPRIVATE" value="example.com" />
        <entry key="GOTOOLCHAIN" value="go1.25.6" />
      </map>
    </environment>
  </component>
</project>
`), 0644); err != nil {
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
	if !strings.Contains(string(gwXML), `name="GOTOOLCHAIN" value="local"`) {
		t.Fatalf("gateway XML missing GOTOOLCHAIN=local:\n%s", string(gwXML))
	}
	if strings.Contains(string(gwXML), `<parameters value="-config &#34;$PROJECT_DIR$`) || strings.Contains(string(gwXML), `<parameters value="-config $PROJECT_DIR$`) {
		t.Fatalf("gateway XML parameters must not rely on unexpanded $PROJECT_DIR$ macro:\n%s", string(gwXML))
	}
	canonRoot, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	wantCfgParam := `value="-config ` + filepath.ToSlash(filepath.Join(canonRoot, ".goairix", "run", "gateway.yaml")) + `"`
	if !strings.Contains(string(gwXML), wantCfgParam) {
		t.Fatalf("gateway XML missing concrete -config path %q:\n%s", wantCfgParam, string(gwXML))
	}
	if !strings.Contains(string(gwXML), `<module name="`+filepath.Base(canonRoot)+`"`) {
		t.Fatalf("gateway XML module should match workspace directory basename %q:\n%s", filepath.Base(canonRoot), string(gwXML))
	}
	if got := formatGoLandConfigParam(`/Users/dev/my stack/.goairix/run/orders.yaml`); got != `-config "/Users/dev/my stack/.goairix/run/orders.yaml"` {
		t.Fatalf("formatGoLandConfigParam(spaces) = %q", got)
	}

	// Verify VS Code settings.json preserved user settings and pinned go.goroot + GOTOOLCHAIN=local.
	settingsBytes, err := os.ReadFile(filepath.Join(vscodeDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settingsDoc map[string]any
	if err := json.Unmarshal(settingsBytes, &settingsDoc); err != nil {
		t.Fatal(err)
	}
	if settingsDoc["editor.tabSize"] != float64(4) {
		t.Fatalf("expected editor.tabSize=4 preserved, got %v", settingsDoc["editor.tabSize"])
	}
	wantVSCodeGoRoot := "${workspaceFolder}/.go/" + sdkName
	if settingsDoc["go.goroot"] != wantVSCodeGoRoot {
		t.Fatalf("go.goroot = %v, want %q", settingsDoc["go.goroot"], wantVSCodeGoRoot)
	}
	toolsEnv, _ := settingsDoc["go.toolsEnvVars"].(map[string]any)
	if toolsEnv["GOTOOLCHAIN"] != "local" || toolsEnv["GOPROXY"] != "https://goproxy.cn,direct" || toolsEnv["GOPRIVATE"] != "example.com" {
		t.Fatalf("unexpected go.toolsEnvVars: %+v", toolsEnv)
	}

	// Verify GoLand .idea/workspace.xml updated GOROOT + GOTOOLCHAIN=local while preserving user state.
	wsXMLBytes, err := os.ReadFile(filepath.Join(ideaDir, "workspace.xml"))
	if err != nil {
		t.Fatal(err)
	}
	wsXML := string(wsXMLBytes)
	for _, want := range []string{
		`<option name="CUSTOM" value="keep" />`,
		`<component name="GOROOT" url="file://$PROJECT_DIR$/.go/` + sdkName + `" />`,
		`<entry key="GOTOOLCHAIN" value="local" />`,
		`<entry key="GOPROXY" value="https://goproxy.cn,direct" />`,
		`<entry key="GOPRIVATE" value="example.com" />`,
	} {
		if !strings.Contains(wsXML, want) {
			t.Errorf(".idea/workspace.xml missing %q:\n%s", want, wsXML)
		}
	}
	if strings.Contains(wsXML, "go1.25.6") {
		t.Errorf(".idea/workspace.xml should have replaced old go1.25.6 entries:\n%s", wsXML)
	}

	// Verify gateway and service subdirectories also received .idea/workspace.xml for standalone GoLand opening.
	for _, sub := range []string{"gateway", "orders"} {
		subXMLPath := filepath.Join(root, sub, ".idea", "workspace.xml")
		subBytes, err := os.ReadFile(subXMLPath)
		if err != nil {
			t.Fatalf("expected %s/.idea/workspace.xml to exist: %v", sub, err)
		}
		subXML := string(subBytes)
		for _, want := range []string{
			`/.go/` + sdkName + `"`,
			`<entry key="GOTOOLCHAIN" value="local" />`,
			`<entry key="GOPROXY" value="https://goproxy.cn,direct" />`,
		} {
			if !strings.Contains(subXML, want) {
				t.Errorf("%s/.idea/workspace.xml missing %q:\n%s", sub, want, subXML)
			}
		}
	}

	gi, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".run/", ".idea/", ".vscode/"} {
		if !strings.Contains(string(gi), want) {
			t.Errorf(".gitignore missing %q:\n%s", want, string(gi))
		}
	}
}

func TestGoLandVcsXMLAutoRegistersSubReposAndRefreshes(t *testing.T) {
	root := t.TempDir()
	writeMinimalGateway(t, filepath.Join(root, "gateway"))
	writeMinimalService(t, filepath.Join(root, "passport"), "passport", "example.com/shop/passport", []string{"http"})
	// Simulate git repositories for stack root, gateway, and passport.
	for _, dir := range []string{root, filepath.Join(root, "gateway"), filepath.Join(root, "passport")} {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// Pre-populate .idea/vcs.xml with only root + gateway (before passport was added).
	ideaDir := filepath.Join(root, ".idea")
	if err := os.MkdirAll(ideaDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ideaDir, "vcs.xml"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="VcsDirectoryMappings">
    <mapping directory="" vcs="Git" />
    <mapping directory="$PROJECT_DIR$/gateway" vcs="Git" />
  </component>
</project>
`), 0644); err != nil {
		t.Fatal(err)
	}

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop",
		Gateway: &Gateway{
			Enabled: true,
			Path:    "./gateway",
			Listen:  "127.0.0.1:8080",
		},
		Services: map[string]Service{
			"passport": {
				Path:  "./passport",
				Route: &Route{Prefix: "/api/passport", StripPrefix: true},
			},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	// RefreshExistingIDEConfigs must detect .idea/ and automatically add passport to .idea/vcs.xml + .run/.
	RefreshExistingIDEConfigs(root)

	vcsBytes, err := os.ReadFile(filepath.Join(ideaDir, "vcs.xml"))
	if err != nil {
		t.Fatalf("expected .idea/vcs.xml: %v", err)
	}
	vcsXML := string(vcsBytes)
	for _, want := range []string{
		`<mapping directory="" vcs="Git" />`,
		`<mapping directory="$PROJECT_DIR$/gateway" vcs="Git" />`,
		`<mapping directory="$PROJECT_DIR$/passport" vcs="Git" />`,
	} {
		if !strings.Contains(vcsXML, want) {
			t.Errorf(".idea/vcs.xml missing %q:\n%s", want, vcsXML)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".run", "goairix-passport.run.xml")); err != nil {
		t.Fatalf("expected RefreshExistingIDEConfigs to create goairix-passport.run.xml: %v", err)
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
