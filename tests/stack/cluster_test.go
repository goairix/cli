package stack_test

import (
	"crypto/sha256"
	"fmt"
	"github.com/goairix/cli/internal/stack"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackManagedCluster(t *testing.T) {
	t.Run("ForeignData", testForeignData)
	t.Run("BootstrapInterruption", testBootstrapInterruption)
	for _, members := range []int{1, 3} {
		name := "single"
		if members == 3 {
			name = "three"
		}
		t.Run(name, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.edit(func(m *stack.Manifest) {
				m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "managed", Members: members}}
			})
			if _, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil {
				t.Fatal("implicit bootstrap")
			}
			f.run(f.cli, "stack", "up", "--bootstrap")
			one := f.project + "-etcd-shared-1"
			ctl := func(args ...string) string {
				return f.run("docker", append([]string{"exec", one, "etcdctl"}, args...)...)
			}
			ids := ctl("member", "list")
			if len(strings.Split(ids, "\n")) != members {
				t.Fatal(ids)
			}
			ctl("put", "/test/preserved", "original")
			if members == 3 {
				f.run("docker", "stop", f.project+"-etcd-shared-3")
				ctl("put", "/test/quorum", "yes")
				if got := ctl("get", "/test/quorum", "--print-value-only"); got != "yes" {
					t.Fatal(got)
				}
			}
			f.run(f.cli, "stack", "down")
			f.run(f.cli, "stack", "up")
			if got := ctl("member", "list"); got != ids {
				t.Fatalf("member identity changed: %s", got)
			}
			if got := ctl("get", "/test/preserved", "--print-value-only"); got != "original" {
				t.Fatal(got)
			}
			f.run(f.cli, "stack", "down")
			vol := one + "-data"
			if got := f.run("docker", "volume", "inspect", "--format", `{{index .Labels "io.goairix.stack.owner"}}`, vol); got != f.owner {
				t.Fatal("unexpected volume ownership")
			}
			// An offline plan must reject resizing, and a missing durable record must never authorize replacement volumes.
			f.edit(func(m *stack.Manifest) { b := m.Backends["shared"]; b.Members = 4 - members; m.Backends["shared"] = b })
			if out, err := localRun(f.root, nil, f.cli, "stack", "plan"); err == nil || !strings.Contains(out, "member count") {
				t.Fatalf("resize plan: %v %s", err, out)
			}
			f.edit(func(m *stack.Manifest) { b := m.Backends["shared"]; b.Members = members; m.Backends["shared"] = b })
			config, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			daemon := f.run("docker", "info", "--format", "{{.ID}}")
			rec := filepath.Join(config, "goairix", "stacks", fmt.Sprintf("%x", sha256.Sum256([]byte(daemon))), f.project, "cluster-shared.json")
			if err = os.Rename(rec, rec+".saved"); err != nil {
				t.Fatal(err)
			}
			for _, flags := range [][]string{{}, {"--bootstrap"}} {
				if out, err := localRun(f.root, nil, f.cli, append([]string{"stack", "up"}, flags...)...); err == nil || !strings.Contains(out, "record") {
					t.Fatalf("absent record: %v %s", err, out)
				}
			}
			if err = os.Rename(rec+".saved", rec); err != nil {
				t.Fatal(err)
			}
			f.run("docker", "volume", "rm", vol)
			if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "missing") {
				t.Fatalf("missing volume accepted without bootstrap: %v %s", err, out)
			}
			if members == 3 {
				if out, err := localRun(f.root, nil, f.cli, "stack", "up", "--bootstrap"); err == nil || !strings.Contains(out, "remains") {
					t.Fatalf("partial cluster reset: %v %s", err, out)
				}
				if _, err := localRun("", nil, "docker", "volume", "inspect", vol); err == nil {
					t.Fatal("missing member recreated beside surviving members")
				}
			} else {
				f.run(f.cli, "stack", "up", "--bootstrap")
				if got := ctl("get", "/test/preserved", "--print-value-only"); got != "" || ctl("member", "list") == ids {
					t.Fatal("cleared cluster did not get a fresh identity and keyspace")
				}
				f.run(f.cli, "stack", "down")
				f.run("docker", "volume", "rm", vol)
			}
			f.run("docker", "volume", "create", "--label", "io.goairix.stack.owner="+f.owner, vol)
			for _, flags := range [][]string{{}, {"--bootstrap"}} {
				if out, err := localRun(f.root, nil, f.cli, append([]string{"stack", "up"}, flags...)...); err == nil || !strings.Contains(out, "identity") {
					t.Fatalf("replacement volume: %v %s", err, out)
				}
			}
			if got := f.run("docker", "run", "--rm", "--network", "none", "--mount", "type=volume,src="+vol+",dst=/data,readonly", "golang:1.26.11", "ls", "-A", "/data"); got != "" {
				t.Fatalf("replacement volume modified: %s", got)
			}
		})
	}
}

func testForeignData(t *testing.T) {
	a, b := newRuntimeFixture(t), newRuntimeFixture(t)
	for _, f := range []runtimeFixture{a, b} {
		f.edit(func(m *stack.Manifest) {
			m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "managed", Members: 1}}
		})
		f.run(f.cli, "stack", "up", "--bootstrap")
		f.run(f.cli, "stack", "down")
		vol := f.project + "-etcd-shared-1-data"
		if f.run("docker", "volume", "inspect", "--format", `{{index .Labels "io.goairix.stack.owner"}}`, vol) != f.owner {
			t.Fatal("unexpected volume ownership")
		}
	}
	a.run(a.cli, "stack", "service", "new", "pending", "--go-module", "example.com/pending", "--components", "http,config-center")
	a.edit(func(m *stack.Manifest) {
		m.ConfigCenter = &stack.ConfigCenter{Backend: "shared", KeyPrefix: "/test-config"}
		s := m.Services["pending"]
		s.ConfigKey = "/test-config/pending"
		m.Services["pending"] = s
	})
	// Both volumes were allocated by this test. Replace only etcd's directory, preserving the original volume marker.
	a.run("docker", "run", "--rm", "--network", "none", "--mount", "type=volume,src="+a.project+"-etcd-shared-1-data,dst=/dst", "--mount", "type=volume,src="+b.project+"-etcd-shared-1-data,dst=/src,readonly", "golang:1.26.11", "sh", "-ec", "mv /dst/etcd /dst/original && cp -a /src/etcd /dst/etcd")
	for _, extra := range [][]string{{}, {"--bootstrap"}} {
		out, err := localRun(a.root, nil, a.cli, append([]string{"stack", "up"}, extra...)...)
		if err == nil || !strings.Contains(out, "identity mismatch") {
			t.Fatalf("foreign data accepted or unexpected rejection: %v %s", err, out)
		}
		member := a.project + "-etcd-shared-1"
		if got := a.run("docker", "inspect", "--format", `{{index .Config.Labels "io.goairix.stack.owner"}}`, member); got != a.owner {
			t.Fatal("cannot identify foreign-data fixture container")
		}
		a.run("docker", "start", member)
		if got := a.run("docker", "exec", member, "etcdctl", "get", "", "--prefix", "--keys-only"); got != "" {
			t.Fatalf("injected cluster gained business keys or init markers: %s", got)
		}
		if got := a.run("docker", "exec", member, "etcdctl", "lease", "list"); !strings.Contains(got, "0 leases") {
			t.Fatal(got)
		}
		a.run("docker", "stop", member)
	}
}

func testBootstrapInterruption(t *testing.T) {
	for _, phase := range []string{"allocated", "bootstrapping"} {
		t.Run(phase, func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.edit(func(m *stack.Manifest) {
				m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "managed", Members: 1}}
			})
			docker, err := exec.LookPath("docker")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			script := `#!/bin/sh
"$REAL_DOCKER" "$@" || exit $?
case "$PHASE:$1:$2" in allocated:volume:create) kill -KILL "$PPID";; esac
case "$PHASE:$1:$*" in bootstrapping:compose:*" up --no-start "*) kill -KILL "$PPID";; esac
`
			if err = os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			env := []string{"REAL_DOCKER=" + docker, "PHASE=" + phase, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
			if out, err := localRun(f.root, env, f.cli, "stack", "up", "--bootstrap"); err == nil {
				t.Fatalf("bootstrap did not stop after %s: %s", phase, out)
			}
			vol := f.project + "-etcd-shared-1-data"
			label := func() string {
				return f.run("docker", "volume", "inspect", "--format", `{{index .Labels "io.goairix.stack.volume"}}`, vol)
			}
			before := label()
			if before == "" {
				t.Fatal("allocated volume has no ID")
			}
			f.run(f.cli, "stack", "up")
			if got := label(); got != before {
				t.Fatal("reallocated original volume")
			}
			if got := f.run("docker", "exec", f.project+"-etcd-shared-1", "etcdctl", "endpoint", "health"); !strings.Contains(got, "healthy") {
				t.Fatal(got)
			}
		})
	}
}

// A changed daemon must stay rejected until explicit bootstrap and an empty target
// are both proved. Use a stopped stack and a disposable labeled volume.
func TestBootstrapAfterDaemonChange(t *testing.T) {
	f := newRuntimeFixture(t)
	marker := filepath.Join(f.root, ".goairix", "daemon")
	dir := filepath.Dir(marker)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("cleared-engine"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Restore only our injected marker so the fixture can also clean up a failed test.
		if data, err := os.ReadFile(marker); err == nil && string(data) == "cleared-engine" {
			if err := os.Remove(marker); err != nil {
				t.Error(err)
			}
		}
	})
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "--bootstrap") {
		t.Fatalf("ordinary up after engine change: %v %s", err, out)
	}
	volume := f.project + "-leftover"
	f.run("docker", "volume", "create", "--label", "io.goairix.stack.owner="+f.owner, volume)
	if out, err := localRun(f.root, nil, f.cli, "stack", "up", "--bootstrap"); err == nil || !strings.Contains(out, volume) {
		t.Fatalf("bootstrap with a surviving volume: %v %s", err, out)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "cleared-engine" {
		t.Fatalf("rejected bootstrap changed daemon: %v %q", err, b)
	}
	f.run("docker", "volume", "rm", volume)
	f.run(f.cli, "stack", "up", "--bootstrap")
	if b, err := os.ReadFile(marker); err != nil || string(b) != f.run("docker", "info", "--format", "{{.ID}}") {
		t.Fatalf("daemon after bootstrap: %v %q", err, b)
	}
	f.run(f.cli, "stack", "up")
}
