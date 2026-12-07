package stack_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
)

func TestStackDevOnlyAppliesOnCommand(t *testing.T) {
	f := newRuntimeFixture(t)
	addr := freeAddr(t)
	upstream := cloneFixture(t, f.base, "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d")
	f.run("git", "-C", upstream, "switch", "-c", "custom-edge")
	if err := os.WriteFile(filepath.Join(upstream, "gateway.yaml"), []byte("server: {shutdown_timeout: 3s}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.run("git", "-C", upstream, "add", "gateway.yaml")
	f.run("git", "-C", upstream, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "project gateway")
	f.edit(func(m *stack.Manifest) {
		m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "managed", Members: 1}}
		m.Gateway = &stack.Gateway{Mode: "managed", Path: "edge", Repo: upstream, Branch: "custom-edge", Listen: addr, ConfigFrom: stack.ConfigFrom{Type: "file"}, Discovery: "static"}
	})
	for _, name := range []string{"passport", "catalog"} {
		f.run(f.cli, "stack", "service", "new", name, "--go-module", "example.com/"+name, "--components", "http")
	}
	dev := func(wantSuccess bool) {
		t.Helper()
		out, err := localRun(f.root, []string{"COMPOSE_REMOVE_ORPHANS=true"}, f.cli, "stack", "dev", "passport", "--lang=zh")
		if (err == nil) != wantSuccess || wantSuccess && !strings.Contains(out, "passport") {
			t.Fatalf("dev (want success %t): %s %v", wantSuccess, out, err)
		}
	}
	dev(false)
	f.run(f.cli, "stack", "up", "--bootstrap")
	identity := func(name string) string {
		return f.run("docker", "inspect", "--format", "{{.Id}} {{.State.StartedAt}} {{.State.Running}}", f.project+"-"+name)
	}
	others := map[string]string{}
	for _, name := range []string{"catalog", "gateway", "etcd-shared-1", "manager-shared-api", "manager-shared-web"} {
		others[name] = identity(name)
	}
	first := identity("passport")
	edit := func(name, old, next string) {
		t.Helper()
		path := filepath.Join(f.root, "passport", name)
		b, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(b), old) {
			t.Fatalf("edit %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(b), old, next, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	client := http.Client{Timeout: 3 * time.Second}
	hello := func(alias, name, want string) {
		t.Helper()
		awaitExample(t, alias+" response", func() (bool, error) {
			res, err := client.Get("http://" + addr + "/api/" + alias + "/hello?name=" + name)
			if err != nil {
				return false, err
			}
			defer func() { _ = res.Body.Close() }()
			var body struct {
				Code    int
				Message string
				Data    struct{ Greeting string }
			}
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				return false, err
			}
			if want == "" {
				return res.StatusCode == http.StatusOK && body.Code == 0 && strings.Contains(body.Message, "hello.max_name_runes"), fmt.Errorf("response %+v", body)
			}
			return body.Code == 200 && body.Data.Greeting == want, fmt.Errorf("response %+v", body)
		})
	}
	const source = "internal/infrastructure/persistence/repository/hello/memory.go"
	edit(source, "Hello, {name}!", "Hi, {name}!")
	edit(source, "Hi, {name}!", "Welcome, {name}!")
	edit("configs/config.yaml", "max_name_runes: 64", "max_name_runes: 3")
	hello("passport", "Alice", "Hello, Alice!")
	if identity("passport") != first {
		t.Fatal("saving files redeployed the service")
	}
	// A failed compilation must leave the previous process serving the old revision.
	edit(source, "package hello", "package ???")
	dev(false)
	if identity("passport") != first {
		t.Fatal("invalid source replaced healthy container")
	}
	edit(source, "package ???", "package hello")
	// An unrelated service can have unfinished edits while its deployed version keeps running.
	if err := os.WriteFile(filepath.Join(f.root, "catalog", "configs", "config.yaml"), []byte("app: ["), 0600); err != nil {
		t.Fatal(err)
	}
	dev(true)
	hello("passport", "Ada", "Welcome, Ada!")
	hello("passport", "Alice", "")
	second := identity("passport")
	if first == second {
		t.Fatal("target container was not replaced")
	}
	edit("configs/config.yaml", "max_name_runes: 3", "max_name_runes: 30")
	dev(true)
	hello("passport", "Alice", "Welcome, Alice!")
	third := identity("passport")
	if third == second {
		t.Fatal("configuration-only change was not applied")
	}
	dev(true)
	if identity("passport") != third {
		t.Fatal("identical inputs restarted the service")
	}
	// Valid YAML rejected by the new process must be recoverable with another targeted command.
	edit("configs/config.yaml", "max_name_runes: 30", "max_name_runes: 0")
	dev(false)
	edit("configs/config.yaml", "max_name_runes: 0", "max_name_runes: 30")
	dev(true)
	hello("passport", "Alice", "Welcome, Alice!")
	hello("catalog", "Alice", "Hello, Alice!")
	for name, before := range others {
		if identity(name) != before {
			t.Fatalf("%s restarted during dev", name)
		}
	}
	// A project-level transport middleware is picked up from the dirty checkout.
	const custom = `package main
import "net/http"
type projectTransport struct { next http.RoundTripper }
func (p projectTransport) RoundTrip(r *http.Request)(*http.Response,error) {
	response,err:=p.next.RoundTrip(r)
	if err==nil { response.Header.Set("X-Project-Gateway","custom-edge") }
	return response,err
}
func init(){ http.DefaultTransport=projectTransport{next:http.DefaultTransport} }
`
	if err := os.WriteFile(filepath.Join(f.root, "edge", "cmd", "gateway", "project_transport.go"), []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	before := identity("passport")
	f.run(f.cli, "stack", "dev", "gateway")
	res, err := client.Get("http://" + addr + "/api/passport/hello?name=Ada")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK || res.Header.Get("X-Project-Gateway") != "custom-edge" {
		t.Fatalf("project middleware: %s %v", res.Status, res.Header)
	}
	if identity("gateway") == others["gateway"] || identity("passport") != before {
		t.Fatal("unexpected container replacement during gateway rebuild")
	}
	for name, id := range others {
		if name != "gateway" && identity(name) != id {
			t.Fatalf("gateway reload restarted %s", name)
		}
	}

	// A gateway that fails after compilation must not prevent unrelated reloads.
	broken := filepath.Join(f.root, "edge", "cmd", "gateway", "fixture_exit.go")
	if err := os.WriteFile(broken, []byte("package main\nimport \"os\"\nfunc init() { os.Exit(17) }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := localRun(f.root, nil, f.cli, "stack", "dev", "gateway"); err == nil {
		t.Fatal("expected gateway activation to fail")
	}
	edit(source, "Welcome, {name}!", "Back, {name}!")
	dev(true)
	if identity("passport") == before {
		t.Fatal("passport did not reload")
	}
	if out := f.run(f.cli, "stack", "status"); !strings.Contains(out, "dev gateway") {
		t.Fatal("lost pending gateway reload", out)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "dev", "gateway")
	hello("passport", "Ada", "Back, Ada!")
	if out := f.run(f.cli, "stack", "status"); strings.Contains(out, "dev gateway") {
		t.Fatal("gateway reload still marked pending", out)
	}
}
