package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestStackManifest(t *testing.T) {
	for _, tc := range []struct {
		extra string
		valid bool
	}{
		{"", true},
		{"backends:\n  shared: {driver: etcd, mode: managed, members: 3}\nconfigCenter: {backend: shared, keyPrefix: /dev/cfg}\nregistry:\n  grpc: {backend: shared, prefix: /dev/grpc}\n", true},
		{"more: 1\n", false}, {"name: duplicate\n", false}, {"backends:\n  shared: {driver: etcd, mode: managed, members: 2}\n", false},
		{"registry:\n  http: {backend: missing, prefix: /http}\n", false}, {"---\nschemaVersion: 1\n", false},
	} {
		t.Run(strings.TrimSpace(tc.extra), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "goairix.stack.yaml"), []byte("schemaVersion: 1\nname: shop-dev\n"+tc.extra), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(root)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t, err=%v", tc.valid, err)
			}
		})
	}
}

func TestInitRejectsGatewayInSkillDirectory(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		parent := t.TempDir()
		path := ".agents/skills/gateway"
		if absolute {
			path = filepath.Join(parent, "shop", path)
		}
		m := Manifest{SchemaVersion: 1, Name: "shop", Gateway: &Gateway{
			Mode: "managed", Path: path, Listen: "127.0.0.1:8080",
			Discovery: "static", ConfigFrom: ConfigFrom{Type: "file"},
		}}
		if err := Init(parent, m); err == nil || !strings.Contains(err.Error(), "reserved stack path") {
			t.Errorf("expected a reserved path error for %s, got %v", path, err)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("published an invalid stack: %v (%v)", entries, err)
		}
	}
}

func TestGatewayConfigSourceCompatibility(t *testing.T) {
	for _, entry := range []string{"configFrom", "routesFrom"} {
		root := t.TempDir()
		base := "schemaVersion: 1\nname: shop\ngateway:\n  mode: managed\n  discovery: static\n  listen: localhost:8080\n"
		put := func(source string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(root, ManifestFile), []byte(base+source), 0600); err != nil {
				t.Fatal(err)
			}
		}
		put("  " + entry + ": {type: file}\n")
		m, err := Load(root)
		if err != nil {
			t.Fatal(err)
		}
		out, err := yaml.Marshal(m)
		if err != nil || !strings.Contains(string(out), "configFrom:") || strings.Contains(string(out), "routesFrom:") {
			t.Fatalf("canonical manifest: %s (%v)", out, err)
		}
		data, err := json.Marshal(m.Gateway)
		if err != nil || !strings.Contains(string(data), `"RoutesFrom":`) {
			t.Fatalf("incompatible applied state: %s (%v)", data, err)
		}
		for _, invalid := range []string{"  " + entry + ": {type: file, typo: true}\n", "  configFrom: {}\n  routesFrom: {type: file}\n", "  configFrom: {type: file}\n  routesFrom: null\n", "  " + entry + ": {type: file}\n  typo: 1\n"} {
			put(invalid)
			if _, err := Load(root); err == nil {
				t.Errorf("accepted %s", invalid)
			}
		}
	}
}
