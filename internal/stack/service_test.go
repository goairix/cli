package stack

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestCheckNewDirectory(t *testing.T) {
	base := t.TempDir()
	if err := CheckNewDirectory(filepath.Join(base, "new")); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{".git", "go.mod", ".goairix.yaml", "goairix.stack.yaml"} {
		t.Run(marker, func(t *testing.T) {
			repo := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, marker), []byte("marker"), 0600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(base, marker)
			if err := os.Symlink(repo, link); err != nil {
				t.Fatal(err)
			}
			if err := CheckNewDirectory(filepath.Join(link, "sub", "new")); err == nil {
				t.Fatal("accepted nested destination")
			}
		})
	}
}

func writeTestFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0640); err != nil {
		t.Fatal(err)
	}
}

func serviceFixture(t *testing.T, root, name, module string) {
	t.Helper()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, name, module, []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
		writeTestFile(t, filepath.Join(root, f), string(files[f].Data))
	}
}

func snapshotService(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		f, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		result[path] = fmt.Sprintf("%o:%x", info.Mode(), sha256.Sum256(f))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStackServiceAdd(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	path := filepath.Join(base, "existing service")
	writeTestFile(t, filepath.Join(root, "goairix.stack.yaml"), "# local configuration\nschemaVersion: 2\nname: test-dev\n")
	serviceFixture(t, path, "orders", "example.com/orders")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "main.go"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "commit.gpgsign=false", "commit", "-qm", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = path
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
	}
	writeTestFile(t, filepath.Join(path, "main.go"), "// local edits\n")
	writeTestFile(t, filepath.Join(path, "local-secret"), "local")
	before := snapshotService(t, path)
	stackBefore := snapshotService(t, root)
	if err := AddService(t.Context(), root, "../existing service", "", true); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(stackBefore, snapshotService(t, root)) {
		t.Fatal("dry run changed stack")
	}
	if err := AddService(t.Context(), root, path, "", false); err != nil {
		t.Fatal(err)
	}
	m, err := Load(root)
	if err != nil || m.Services["orders"].Path != "../existing service" {
		t.Fatalf("service: %+v %v", m, err)
	}
	manifest := filepath.Join(root, "goairix.stack.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil || !strings.Contains(string(data), "# local configuration") {
		t.Fatal("lost comment")
	}
	info, _ := os.Stat(manifest)
	if err := AddService(t.Context(), root, path, "orders", false); err != nil {
		t.Fatal(err)
	}
	now, _ := os.Stat(manifest)
	if !os.SameFile(info, now) {
		t.Fatal("repeat replaced manifest")
	}
	if after := snapshotService(t, path); !maps.Equal(before, after) {
		var diffs []string
		for k, v := range before {
			if av, ok := after[k]; !ok {
				diffs = append(diffs, "removed: "+k)
			} else if av != v {
				diffs = append(diffs, "changed: "+k)
			}
		}
		for k := range after {
			if _, ok := before[k]; !ok {
				diffs = append(diffs, "added: "+k)
			}
		}
		t.Fatalf("attach changed business files or Git metadata: %s", strings.Join(diffs, "; "))
	}
	other := filepath.Join(base, "other")
	serviceFixture(t, other, "other", "example.com/orders")
	for _, tc := range []struct{ path, alias string }{{path, "second"}, {other, "orders"}, {other, "other"}, {base, "outer"}, {root, "stack"}, {filepath.Join(base, "missing"), "missing"}} {
		for _, dry := range []bool{true, false} {
			if err := AddService(t.Context(), root, tc.path, tc.alias, dry); err == nil {
				t.Errorf("accepted %q %q", tc.path, tc.alias)
			}
		}
	}
	child := filepath.Join(other, "nested")
	serviceFixture(t, child, "nested", "example.com/nested")
	link := filepath.Join(base, "linked")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	if err := AddService(t.Context(), root, link, "nested", false); err == nil {
		t.Fatal("accepted service in another project")
	}
	after, _ := os.ReadFile(manifest)
	if !bytes.Equal(data, after) {
		t.Fatal("conflicts changed manifest")
	}

	t.Run("MissingProjectRecord", func(t *testing.T) {
		missing := filepath.Join(base, "missing-record")
		writeTestFile(t, filepath.Join(missing, "go.mod"), "module example.com/missing")
		if err := AddService(t.Context(), root, missing, "missing", false); err == nil || !strings.Contains(err.Error(), ".goairix.yaml") {
			t.Fatalf("missing record: %v", err)
		}
	})
	t.Run("MissingRequestedComponent", func(t *testing.T) {
		custom := "schemaVersion: 2\nname: test-dev\ninfra:\n  etcd:\n    enabled: true\nservices:\n  orders: {path: '../existing service', configMode: etcd}\n"
		writeTestFile(t, manifest, custom)
		for _, dry := range []bool{true, false} {
			err := AddService(t.Context(), root, path, "orders", dry)
			if err == nil || !strings.Contains(err.Error(), "config-center") {
				t.Fatalf("missing component: %v", err)
			}
		}
		if got, _ := os.ReadFile(manifest); string(got) != custom {
			t.Fatal("changed manifest after missing component")
		}
	})
}

func TestAttachmentGatewayEligibility(t *testing.T) {
	for _, tc := range []struct {
		name, discovery            string
		listens, hasGateway, route bool
	}{
		{name: "static http", discovery: "static", listens: true, route: true},
		{name: "registry without gateway SDK", discovery: "registry", listens: true},
		{name: "registry with gateway SDK", discovery: "registry", listens: true, hasGateway: true, route: true},
		{name: "closed http", discovery: "static"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &Gateway{Enabled: true, Discovery: tc.discovery}
			a := ServiceAttachment{
				Manifest:    Manifest{Gateway: g},
				ServicePlan: ServicePlan{Alias: "orders", Name: "actual-name", HTTPEnabled: tc.listens},
			}
			p := scaffold.Project{Components: []string{"http"}}
			if tc.hasGateway {
				p.Components = append(p.Components, "gateway")
			}
			a.setDefaults(p)
			routed := a.Binding.Route != nil
			if routed != tc.route || a.Binding.ConfigMode != "" {
				t.Fatalf("unexpected default bindings: %+v", a.Binding)
			}
			if tc.listens && !routed && a.GatewayNote.En == "" {
				t.Fatal("missing explanation for skipped gateway")
			}
		})
	}
}

func TestAttachmentRejectsChangedStackAfterPrompt(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	manifest := filepath.Join(root, ManifestFile)
	original := "schemaVersion: 2\nname: test-dev\n"
	changed := original + "gateway: {enabled: true, listen: '127.0.0.1:8000', discovery: static}\n"
	writeTestFile(t, manifest, original)
	serviceFixture(t, filepath.Join(base, "orders"), "orders", "example.org/orders")
	err := AttachService(t.Context(), root, "../orders", "", func(a ServiceAttachment) (Service, error) {
		writeTestFile(t, manifest, changed)
		return a.Binding, nil
	}, false)
	if err == nil || !strings.Contains(err.Error(), "stack manifest changed") {
		t.Fatalf("unexpected result after concurrent edit: %v", err)
	}
	if got, err := os.ReadFile(manifest); err != nil || string(got) != changed {
		t.Fatal("registration overwrote a concurrent stack edit")
	}
}

func TestAttachmentRetainsOtherServiceAddedDuringPrompt(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: test-dev\n")
	for _, name := range []string{"orders", "users"} {
		serviceFixture(t, filepath.Join(base, name), name, "example.org/"+name)
	}
	err := AttachService(t.Context(), root, "../orders", "", func(a ServiceAttachment) (Service, error) {
		err := AddService(t.Context(), root, "../users", "", false)
		return a.Binding, err
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(root)
	if err != nil || m.Services["orders"].Path != "../orders" || m.Services["users"].Path != "../users" {
		t.Fatalf("missing service after concurrent registration: %v, %v", m.Services, err)
	}
}

func TestAddServiceFromAnotherStack(t *testing.T) {
	base := t.TempDir()
	owner, consumer := filepath.Join(base, "dao"), filepath.Join(base, "ci")
	writeTestFile(t, filepath.Join(owner, ManifestFile), "schemaVersion: 2\nname: dao\n")
	writeTestFile(t, filepath.Join(owner, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTestFile(t, filepath.Join(consumer, ManifestFile), "schemaVersion: 2\nname: ci\n")
	serviceFixture(t, filepath.Join(owner, "passport"), "passport", "example.com/passport")
	serviceFixture(t, filepath.Join(owner, "local", "private"), "private", "example.com/private")
	serviceFixture(t, filepath.Join(owner, ".agents", "skills", "greeter"), "greeter", "example.com/greeter")
	before := snapshotService(t, owner)
	for _, dry := range []bool{true, false} {
		for _, source := range []string{"../dao/local/private", "../dao/.agents/skills/greeter"} {
			if err := AddService(t.Context(), consumer, source, "", dry); err == nil {
				t.Errorf("accepted reserved source %s in another stack", source)
			}
		}
		if err := AddService(t.Context(), owner, ".agents/skills/greeter", "", dry); err == nil {
			t.Error("accepted service in the stack skill directory")
		}
		if err := AddService(t.Context(), consumer, "../dao/passport", "", dry); err != nil {
			t.Fatal(err)
		}
	}
	m, err := Load(consumer)
	if err != nil || m.Services["passport"].Path != "../dao/passport" {
		t.Fatalf("cross-stack registration: %+v %v", m.Services, err)
	}
	if _, err := BuildPlan(consumer, m); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, snapshotService(t, owner)) {
		t.Fatal("attachment changed the source stack")
	}
}

func TestRemoveService(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: demo\n")
	serviceFixture(t, filepath.Join(root, "orders"), "orders", "example.org/orders")
	if err := AddService(t.Context(), root, "orders", "orders", false); err != nil {
		t.Fatal(err)
	}
	if err := RemoveService(t.Context(), root, "orders"); err != nil {
		t.Fatal(err)
	}
	m, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Services["orders"]; ok {
		t.Fatalf("expected orders removed from manifest, got %+v", m.Services)
	}
	if _, err := os.Stat(filepath.Join(root, "orders", "main.go")); err != nil {
		t.Fatalf("RemoveService must preserve source directory: %v", err)
	}
	if err := RemoveService(t.Context(), root, "orders"); err == nil {
		t.Fatal("expected error removing unknown service")
	}
}
