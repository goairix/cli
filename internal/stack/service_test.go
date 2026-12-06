package stack

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/goairix/cli/internal/scaffold"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	writeTestFile(t, filepath.Join(root, "goairix.stack.yaml"), "# local configuration\nschemaVersion: 1\nname: test-dev\n")
	serviceFixture(t, path, "orders", "example.com/orders")
	for _, args := range [][]string{{"init", "-q"}, {"add", "main.go"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "initial"}} {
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
	if !maps.Equal(before, snapshotService(t, path)) {
		t.Fatal("attach changed business files or Git metadata")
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
		custom := "schemaVersion: 1\nname: test-dev\nbackends:\n  etcd: {driver: etcd, mode: managed, members: 1}\nconfigCenter: {backend: etcd, keyPrefix: /dev/config}\nservices:\n  orders: {path: '../existing service', configKey: /dev/config/orders}\n"
		writeTestFile(t, manifest, custom)
		for _, dry := range []bool{true, false} {
			err := AddService(t.Context(), root, path, "orders", dry)
			if err == nil || !strings.Contains(err.Error(), "goairix add config-center") {
				t.Fatalf("missing component: %v", err)
			}
		}
		if got, _ := os.ReadFile(manifest); string(got) != custom {
			t.Fatal("changed manifest after missing component")
		}
	})
}
