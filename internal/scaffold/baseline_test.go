package scaffold

import (
	"crypto/sha1" // Git blob IDs in the pinned app revision use SHA-1.
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Every tracked app path is accounted for independently of the pack's own manifest.
// Optional sibling checkout additionally verifies the fixture against the actual Git tree.
func TestPinnedAppTree(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/app-layout.tsv")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if lines[0] != "# app "+pack.AppCommit {
		t.Fatal("update the baseline inventory for the selected app commit")
	}
	type entry struct{ blob, owner, check string }
	baseline := map[string]entry{}
	for _, row := range lines[2:] {
		f := strings.Split(row, "\t")
		if len(f) != 4 || len(f[0]) != 40 || baseline[f[3]].blob != "" {
			t.Fatalf("bad baseline entry %s", row)
		}
		baseline[f[3]] = entry{f[0], f[1], f[2]}
	}
	t.Run("upstream", func(t *testing.T) {
		repo := filepath.Join("..", "..", "..", "app")
		if _, err := os.Stat(filepath.Join(repo, ".git")); os.IsNotExist(err) {
			t.Skip("standalone checkout; using pinned inventory")
		}
		b, err := exec.Command("git", "-C", repo, "ls-tree", "-r", pack.AppCommit).Output()
		if err != nil {
			t.Fatal(err)
		}
		tree := map[string]string{}
		for _, row := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			meta, name, _ := strings.Cut(row, "\t")
			tree[name] = strings.Fields(meta)[2]
		}
		if len(tree) != len(baseline) {
			t.Fatalf("%d tracked app paths, %d accounted for", len(tree), len(baseline))
		}
		for name, e := range baseline {
			if tree[name] != e.blob {
				t.Errorf("app blob changed: %s", name)
			}
		}
	})
	allComponents := slices.Sorted(maps.Keys(pack.Catalog.Components))
	if !slices.Equal(pack.Catalog.Aliases["full"], allComponents) {
		t.Fatalf("manifest alias full = %v, want %v", pack.Catalog.Aliases["full"], allComponents)
	}
	for label, choices := range map[string][]string{"full": {"full"}, "http": {"http"}, "health": {"health"}} {
		t.Run(label, func(t *testing.T) {
			p, err := NewProject(pack, "app", "github.com/goairix/app", choices)
			if err != nil {
				t.Fatal(err)
			}
			files, err := pack.Render(p)
			if err != nil {
				t.Fatal(err)
			}
			outputs, err := GeneratedPaths(files)
			if err != nil {
				t.Fatal(err)
			}
			upstreamPaths := make(map[string]bool, len(baseline))
			for name, e := range baseline {
				// Contracts share app's layout and qualify descriptor filenames per service.
				if strings.HasPrefix(name, "api/proto/common/v1/") || strings.HasPrefix(name, "api/generated/go/proto/common/v1/") {
					name = path.Join(path.Dir(name), p.ProtoFilePrefix()+"_"+path.Base(name))
				}
				upstreamPaths[name] = true
				f, found := files[name]
				switch e.check {
				case "-":
					if found {
						t.Errorf("unclassified/replaced app source reappeared: %s", name)
					}
					continue
				case "output":
					want := !strings.HasPrefix(name, "api/") || p.Has("grpc-server")
					if want != slices.Contains(outputs, name) {
						t.Errorf("generated output %s: expected %v", name, want)
					}
					continue
				case "path", "blob", "full-blob":
				default:
					t.Fatalf("unknown comparison for %s", name)
				}
				want := e.owner == "base"
				for _, alternatives := range strings.Split(e.owner, "|") {
					if !slices.ContainsFunc(strings.Split(alternatives, "+"), func(c string) bool { return !p.Has(c) }) {
						want = true
					}
				}
				if want != found {
					t.Errorf("%s (%s): expected present=%v", name, e.owner, want)
				}
				if found && (e.check == "blob" || (label == "full" && e.check == "full-blob")) {
					header := []byte(fmt.Sprintf("blob %d%c", len(f.Data), 0))
					if fmt.Sprintf("%x", sha1.Sum(append(header, f.Data...))) != e.blob {
						t.Errorf("%s differs from app's shared source", name)
					}
				}
			}
			// Reject new framework files that only exist in the scaffold.
			for _, name := range append(slices.Collect(maps.Keys(files)), outputs...) {
				if upstreamPaths[name] || name == recordPath {
					continue
				}
				if helloFile(name) {
					continue
				}
				t.Errorf("unexpected path outside the app layout or Hello module: %s", name)
			}
			checkAppConfig(t, p, files["configs/config.yaml"].Data)
		})
	}
}

// Compare each selected section including defaults. Hello owns its validation/JWT claims;
// deployment-specific identifiers are interpolated from the requested project name.
func checkAppConfig(t *testing.T, p Project, rendered []byte) {
	t.Helper()
	upstream, err := os.ReadFile("testdata/app-config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := yaml.Unmarshal(upstream, &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(rendered, &got); err != nil {
		t.Fatal(err)
	}
	delete(want, "third_party") // WeChat and TTS belong to the original app's business modules.
	delete(want, "file")        // File upload policies belong to the original app's file module.
	delete(got, "hello")
	for key, component := range map[string]string{"config_center": "config-center", "database": "database", "redis": "redis", "cache": "redis", "etcd": "registry", "grpc_client": "grpc-client", "gateway": "gateway", "monitor": "observability", "storage": "storage", "message_queue": "mq", "security": "websocket"} {
		if !p.Has(component) {
			delete(want, key)
		}
	}
	server := want["server"].(map[string]any)
	for key, component := range map[string]string{"http": "http", "grpc": "grpc-server", "websocket": "websocket", "health": "health", "event": "mq"} {
		if !p.Has(component) {
			delete(server, key)
		}
	}
	if p.Has("config-center") {
		want["config_center"].(map[string]any)["etcd"].(map[string]any)["key"] = "/" + p.Name + "/config"
	}
	if p.Has("database") {
		want["database"].(map[string]any)["database"] = p.DatabaseName()
	}
	if p.Has("websocket") {
		jwt := want["security"].(map[string]any)["jwt"].(map[string]any)
		jwt["issuer"], jwt["audience"] = "", ""
	}
	if p.Has("mq") {
		want["message_queue"].(map[string]any)["prefix"] = p.Name
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected config section %s", k)
		}
	}
	for k, expected := range want {
		if !reflect.DeepEqual(expected, got[k]) {
			t.Errorf("config.%s differs from app\nwant: %v\ngot:  %v", k, expected, got[k])
		}
	}
}
