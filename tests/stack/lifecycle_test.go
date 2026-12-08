package stack_test

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestStackLifecycleRecovery(t *testing.T) {
	if os.Getenv("GOAIRIX_STACK_E2E") != "1" {
		t.Skip("set GOAIRIX_STACK_E2E=1")
	}
	t.Run("RemovedService", testRemovedService)
	f := newRuntimeFixture(t)
	f.edit(func(m *stack.Manifest) {
		m.Backends = map[string]stack.Backend{"db": {Driver: "etcd", Mode: "managed", Members: 1}}
	})
	f.run(f.cli, "stack", "up", "--bootstrap")
	if out := f.run(f.cli, "stack", "status"); !strings.Contains(out, "quorum and leader verified") {
		t.Fatal(out)
	}
	if out := f.run(f.cli, "--lang=zh", "stack", "status"); !strings.Contains(out, "已部署") || !strings.Contains(out, "已验证多数派和主节点") {
		t.Fatal(out)
	}
	if err := os.Rename(filepath.Join(f.root, stack.ManifestFile), filepath.Join(f.root, "moved.yaml")); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "down")
	f.run(f.cli, "stack", "down")
	if got := f.run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+f.project); got != "" {
		t.Fatal(got)
	}
}

func testRemovedService(t *testing.T) {
	f := newRuntimeFixture(t)
	for _, name := range []string{"order", "user"} {
		dir := filepath.Join(f.base, name)
		if err := os.MkdirAll(filepath.Join(dir, "configs"), 0700); err != nil {
			t.Fatal(err)
		}
		pack, err := scaffold.EmbeddedPack()
		if err != nil {
			t.Fatal(err)
		}
		p := scaffold.Project{SchemaVersion: 1, CLIVersion: scaffold.Version, Name: name, Module: "example.com/" + name, Template: pack.Lock, Components: []string{"http"}}
		b, err := yaml.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{".goairix.yaml": b, "go.mod": []byte("module " + p.Module + "\ngo 1.26.11\n"), "main.go": []byte(`package main
import("net/http";"os")
func main(){http.ListenAndServe(":"+os.Getenv("SERVER_HTTP_PORT"),http.NotFoundHandler())}`), "configs/config.yaml": []byte("app: {name: " + name + "}\nserver: {http: {enabled: true, host: localhost, port: 8080}}\n")}
		for path, data := range files {
			if err = os.WriteFile(filepath.Join(dir, path), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		f.run(f.cli, "stack", "service", "add", dir)
	}
	// Bind a real socket and ensure failure leaves zero candidate business containers.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	f.edit(func(m *stack.Manifest) {
		s := m.Services["order"]
		s.HTTP = &stack.HTTPBinding{Publish: addr}
		m.Services["order"] = s
	})
	var progress strings.Builder
	err = stack.Up(t.Context(), f.root, false, locale.English, &progress)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err == nil {
		t.Fatal("claimed occupied port")
	}
	if strings.Contains(progress.String(), "deployment complete") {
		t.Fatalf("failed deployment reported success: %s", progress.String())
	}
	if got := f.run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+f.project); got != "" {
		t.Fatal(got)
	}
	// Two invocations race for the same stack directory lock.
	ch := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			out, err := localRun(f.root, nil, f.cli, "stack", "up")
			if err != nil {
				t.Log(out)
			}
			ch <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}
	id := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-user")
	impostor := t.TempDir()
	manifest, err := os.ReadFile(filepath.Join(f.root, stack.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(impostor, stack.ManifestFile), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(impostor, nil, f.cli, "stack", "down"); err == nil || !strings.Contains(out, "different stack") {
		t.Fatalf("foreign down %v %s", err, out)
	}
	f.edit(func(m *stack.Manifest) { delete(m.Services, "order") })
	progress.Reset()
	if err := stack.Up(t.Context(), f.root, false, locale.English, &progress); err != nil {
		t.Fatal(err)
	}
	assertProgressOrder(t, progress.String(), "Building images for user", "Reusing running container "+f.project+"-user",
		"Checking readiness of user", "Stopping container "+f.project+"-order", "deployment complete.")
	if got := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-user"); got != id {
		t.Fatal("untouched user recreated")
	}
	if _, err := localRun(f.root, nil, "docker", "container", "inspect", f.project+"-order"); err == nil {
		t.Fatal("removed service remains")
	}
	if err = os.Rename(filepath.Join(f.base, "user"), filepath.Join(f.base, "moved-user")); err != nil {
		t.Fatal(err)
	}
	progress.Reset()
	if err := stack.Down(t.Context(), f.root, locale.Chinese, &progress); err != nil {
		t.Fatal(err)
	}
	assertProgressOrder(t, progress.String(), "正在停止容器 "+f.project+"-user", "正在移除网络 "+f.project+"-net", "已停止。")
	if out := f.run(f.cli, "stack", "down"); out != "" {
		t.Fatalf("redirected down emitted progress: %q", out)
	}
}

func assertProgressOrder(t *testing.T, output string, steps ...string) {
	t.Helper()
	rest := output
	for _, step := range steps {
		var found bool
		_, rest, found = strings.Cut(rest, step)
		if !found {
			t.Fatalf("missing or out-of-order step %q in:\n%s", step, output)
		}
	}
}
