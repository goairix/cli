package stack_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
	"gopkg.in/yaml.v3"
)

type runtimeFixture struct {
	root, base, cli, project, owner string
	t                               *testing.T
}

func localRun(dir string, env []string, cmd string, args ...string) (string, error) {
	c := exec.Command(cmd, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	c.Stdout = &out
	c.Stderr = &out
	err := c.Run()
	return strings.TrimSpace(out.String()), err
}
func (f runtimeFixture) run(cmd string, args ...string) string {
	f.t.Helper()
	text, err := localRun(f.root, nil, cmd, args...)
	if err != nil {
		f.t.Fatalf("%s %v: %v\n%s", cmd, args, err, text)
	}
	return text
}
func newRuntimeFixture(t *testing.T) runtimeFixture {
	t.Helper()
	if os.Getenv("GOAIRIX_STACK_E2E") != "1" {
		t.Skip("set GOAIRIX_STACK_E2E=1")
	}
	for _, args := range [][]string{{"compose", "version"}, {"info", "--format", "{{.ID}}"}} {
		if out, err := localRun("", nil, "docker", args...); err != nil {
			t.Fatalf("Docker Compose and daemon required: %v %s", err, out)
		}
	}
	base := t.TempDir()
	name := "e2e-" + strings.ToLower(rand.Text()[:12])
	cli := filepath.Join(base, "goairix")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	if out, err := localRun("../..", []string{"GOWORK=off"}, "go", "build", "-o", cli, "./cmd/goairix"); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	f := runtimeFixture{root: base, base: base, cli: cli, project: "goairix-" + name, t: t}
	f.run(cli, "stack", "init", name)
	f.root = filepath.Join(base, name)
	real, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.owner = fmt.Sprintf("%x", sha256.Sum256([]byte(real)))
	t.Cleanup(func() {
		if out, err := localRun(f.root, nil, f.cli, "stack", "down"); err != nil {
			t.Errorf("cleanup: %s", out)
		}
		for _, kind := range []string{"volume", "image"} {
			args := []string{kind, "ls", "-q", "--filter", "label=io.goairix.stack.owner=" + f.owner}
			out, err := localRun("", nil, "docker", args...)
			if err != nil {
				t.Error(err)
				continue
			}
			for _, id := range strings.Fields(out) {
				if _, err := localRun("", nil, "docker", kind, "rm", id); err != nil {
					t.Errorf("could not clean up fixture %s %s", kind, id)
				}
			}
		}
		// The durable cluster ledger is outside the temporary stack. Reclaim only this test's verified record.
		base, err := os.UserConfigDir()
		if err != nil {
			t.Error(err)
			return
		}
		daemon, err := localRun("", nil, "docker", "info", "--format", "{{.ID}}")
		if err != nil {
			return
		}
		dir := filepath.Join(base, "goairix", "stacks", fmt.Sprintf("%x", sha256.Sum256([]byte(daemon))), f.project)
		b, err := os.ReadFile(filepath.Join(dir, "runtime.json"))
		if os.IsNotExist(err) {
			return
		}
		var record struct{ Owner, Project, Daemon, Stage string }
		if err != nil || json.Unmarshal(b, &record) != nil || record.Owner != f.owner || record.Project != f.project || record.Daemon != daemon || record.Stage != "stopped" {
			t.Errorf("preserved unidentified fixture history at %s", dir)
			return
		}
		if err = os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return f
}
func (f runtimeFixture) edit(fn func(*stack.Manifest)) {
	f.t.Helper()
	m, err := stack.Load(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	fn(&m)
	b, err := yaml.Marshal(m)
	if err != nil {
		f.t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, stack.ManifestFile), b, 0600); err != nil {
		f.t.Fatal(err)
	}
}
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestStackHTTP(t *testing.T) {
	f := newRuntimeFixture(t)
	addr := freeAddr(t)
	target := filepath.Join(f.root, "business with spaces")
	upstream := filepath.Join(f.base, "upstream")
	f.run(f.cli, "stack", "service", "new", "hello", "--go-module", "example.com/test/hello", "--components", "http", "--dir", target, "--repo", upstream, "--branch", "dev")
	configFile := filepath.Join(target, "configs", "config.yaml")
	original, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(original), "max_name_runes: 64", "max_name_runes: 7", 1)
	if changed == string(original) {
		t.Fatal("missing business configuration baseline")
	}
	if err = os.WriteFile(configFile, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	f.edit(func(m *stack.Manifest) {
		s := m.Services["hello"]
		s.HTTP = &stack.HTTPBinding{Publish: addr}
		m.Services["hello"] = s
	})
	f.run("git", "-C", target, "switch", "-c", "dev")
	f.run("git", "-C", target, "add", ".")
	f.run("git", "-C", target, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "dev fixture")
	before := f.run("git", "-C", target, "status", "--porcelain=v1")
	if err := os.Rename(target, upstream); err != nil {
		t.Fatal(err)
	}
	if got := f.run(f.cli, "stack", "plan"); !strings.Contains(got, "clone branch dev") {
		t.Fatal(got)
	}
	f.run(f.cli, "stack", "up")
	if got := f.run("git", "-C", target, "branch", "--show-current"); got != "dev" {
		t.Fatal(got)
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/hello?name=Goairix")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(data), "Goairix") {
		t.Fatalf("unexpected hello: %d %s", resp.StatusCode, data)
	}
	limited, err := c.Get("http://" + addr + "/hello?name=12345678")
	if err != nil {
		t.Fatal(err)
	}
	var failure struct{ Code int }
	err = json.NewDecoder(limited.Body).Decode(&failure)
	if err := limited.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if err != nil || failure.Code == 200 {
		t.Fatalf("rendered config ignored business limit: %v %+v", err, failure)
	}
	if out := f.run("docker", "ps", "-q", "--filter", "label=com.docker.compose.project="+f.project); len(strings.Fields(out)) != 1 {
		t.Fatalf("unexpected containers: %s", out)
	}
	first := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello")
	f.run(f.cli, "stack", "up")
	if got := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello"); got != first {
		t.Fatal("unchanged container recreated")
	}
	f.run(f.cli, "stack", "down")
	if got := f.run("git", "-C", target, "status", "--porcelain=v1"); got != before {
		t.Fatalf("service checkout changed: %s", got)
	}
	t.Run("RecoveryAfterCreate", func(t *testing.T) {
		for _, phase := range []string{"network", "container"} {
			for _, cmd := range []string{"up", "down"} {
				t.Run(phase+"-"+cmd, func(t *testing.T) {
					x := newRuntimeFixture(t)
					x.run(x.cli, "stack", "service", "add", target)
					real, err := exec.LookPath("docker")
					if err != nil {
						t.Fatal(err)
					}
					bin := t.TempDir()
					const intercept = `#!/bin/sh
"$REAL_DOCKER" "$@" || exit $?
case "$PHASE:$1:$2" in network:network:create) kill -KILL "$PPID";; esac
case "$PHASE:$1:$*" in container:compose:*" up --no-start "*) kill -KILL "$PPID";; esac
`
					if err = os.WriteFile(filepath.Join(bin, "docker"), []byte(intercept), 0700); err != nil {
						t.Fatal(err)
					}
					if out, err := localRun(x.root, []string{"REAL_DOCKER=" + real, "PHASE=" + phase, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}, x.cli, "stack", "up"); err == nil {
						t.Fatalf("CLI survived injected interruption: %s", out)
					}
					x.run(x.cli, "stack", cmd)
					running := x.run("docker", "ps", "-q", "--filter", "label=com.docker.compose.project="+x.project)
					network := x.run("docker", "network", "ls", "-q", "--filter", "label=com.docker.compose.project="+x.project)
					if cmd == "up" && (len(strings.Fields(running)) != 1 || len(strings.Fields(network)) != 1) {
						t.Fatalf("partial up: %s, %s", running, network)
					}
					if cmd == "down" && (running != "" || network != "") {
						t.Fatalf("incomplete down: %s, %s", running, network)
					}
				})
			}
		}
	})

}
