package stack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/stack"
)

func gatewayHello(t *testing.T, addr string) {
	t.Helper()
	waitGatewayGreeting(t, addr, "Goairix", "Hello, Goairix!")
}

func waitGatewayGreeting(t *testing.T, addr, name, want string) {
	t.Helper()
	client := http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	var body []byte
	var err error
	for time.Now().Before(deadline) {
		var res *http.Response
		res, err = client.Get("http://" + addr + "/api/service/hello?name=" + name)
		if err == nil {
			body, err = io.ReadAll(res.Body)
			if err := res.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if err == nil && res.StatusCode == 200 && strings.Contains(string(body), want) && strings.Contains(string(body), "trace_id") {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("gateway request for %s: expected %q, got %s (%v)", name, want, body, err)
}

// A healthy publisher must continue serving while the CLI reconciles the same inputs.
func repeatUpUnderTraffic(t *testing.T, f runtimeFixture, addr string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		out, err := localRun(f.root, nil, f.cli, "stack", "up")
		if err != nil {
			err = fmt.Errorf("repeat up: %w\n%s", err, out)
		}
		done <- err
	}()
	client := http.Client{Timeout: 2 * time.Second}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		res, err := client.Get("http://" + addr + "/api/service/hello?name=Goairix")
		if err != nil {
			t.Errorf("request interrupted during repeat up: %v", err)
		} else {
			body, readErr := io.ReadAll(res.Body)
			closeErr := res.Body.Close()
			if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || !strings.Contains(string(body), "Hello, Goairix!") {
				t.Errorf("request during repeat up: HTTP %d, %s, %v", res.StatusCode, body, errors.Join(readErr, closeErr))
			}
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		case <-ticker.C:
		}
	}
}

// Change the remote document between admission and Docker starting the publisher.
// Killing this CLI while its Docker child is returning leaves the observed lease unrecorded.
func interruptFirstPublication(t *testing.T, f runtimeFixture) {
	t.Helper()
	realDocker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	const script = `#!/bin/sh
set -eu
if [ "$1" = start ] && [ "$("$REAL_DOCKER" inspect -f '{{.Name}}' "$2")" = "/$TEST_PROJECT-hello" ]; then
    "$REAL_DOCKER" exec "$TEST_PROJECT-etcd-internal-1" etcdctl put /dev/config/hello "$REMOTE_DOCUMENT"
    "$REAL_DOCKER" "$@"
    kill -KILL "$PPID"
    exit 0
fi
exec "$REAL_DOCKER" "$@"
`
	if err = os.WriteFile(filepath.Join(shim, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m, err := stack.Load(f.root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := stack.BuildPlan(f.root, m)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(p.Services[0].Config, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["app"].(map[string]any)["name"] = "other"
	cfg["gateway"].(map[string]any)["etcd"].(map[string]any)["prefix"] = "/other"
	for _, proto := range []string{"http", "grpc"} {
		cfg["server"].(map[string]any)[proto].(map[string]any)["host"] = "127.0.0.1"
	}
	cfg["hello"].(map[string]any)["max_name_runes"] = 7
	remote, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out, err := localRun(f.root, []string{"PATH=" + shim + string(os.PathListSeparator) + os.Getenv("PATH"), "REAL_DOCKER=" + realDocker, "TEST_PROJECT=" + f.project, "REMOTE_DOCUMENT=" + string(remote)}, f.cli, "stack", "up", "--bootstrap")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected to interrupt stack up at publisher startup: %v\n%s", err, out)
	}
}

// Replay all writes, including keys deleted before inspection. A final event in the same
// watch establishes that every change up to the end of this test has been delivered.
func checkHTTPPoolHistory(t *testing.T, client *clientv3.Client, from int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const marker = "/fixture/history-end"
	end, err := client.Put(ctx, marker, "done")
	if err != nil {
		t.Fatal(err)
	}
	watch := client.Watch(ctx, "/", clientv3.WithPrefix(), clientv3.WithRev(from))
	for resp := range watch {
		if err := resp.Err(); err != nil {
			t.Fatal(err)
		}
		for _, event := range resp.Events {
			key := string(event.Kv.Key)
			if key == marker && event.Kv.ModRevision == end.Header.Revision {
				return
			}
			if !strings.HasPrefix(key, "/http/hello/") {
				t.Fatalf("unexpected registry event at revision %d for %s", event.Kv.ModRevision, key)
			}
		}
	}
	t.Fatalf("registry watch ended before revision %d: %v", end.Header.Revision, ctx.Err())
}

func checkProtocolAddresses(t *testing.T, f runtimeFixture, backend etcdFixture, edgeNet, serviceDir string) {
	t.Helper()
	privateNet := f.project + "-net"
	holder := f.project + "-ns-hello"
	ip := func(network string) string {
		return fixtureDocker(t, "inspect", "-f", fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, network), holder)
	}
	edgeIP, privateIP := ip(edgeNet), ip(privateNet)
	if net.ParseIP(edgeIP) == nil || net.ParseIP(privateIP) == nil || edgeIP == privateIP {
		t.Fatalf("expected distinct gateway and private IPs, got %q and %q", edgeIP, privateIP)
	}
	pool, err := backend.Client.Get(t.Context(), "/http/hello/", clientv3.WithPrefix())
	if err != nil || len(pool.Kvs) != 1 {
		t.Fatalf("HTTP pool: %v, %v", pool, err)
	}
	var row struct {
		Host string
		Port int
	}
	if err = json.Unmarshal(pool.Kvs[0].Value, &row); err != nil || row.Host != edgeIP || row.Port != 8080 || pool.Kvs[0].Lease == 0 {
		t.Fatalf("expected leased HTTP record at %s:8080, got %s (%v)", edgeIP, pool.Kvs[0].Value, err)
	}
	const consumer = `package main
import (
	"context"
	"fmt"
	"log"
	"time"

	pb "example.com/stack/hello/api/generated/go/proto/hello/v1"
	"github.com/goairix/registry"
	registryetcd "github.com/goairix/registry/backend/etcd"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)
func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	backend, err := registryetcd.New(clientv3.Config{Endpoints: []string{"http://etcd-internal-1:2379"}}, 10*time.Second)
	if err != nil { log.Fatal(err) }
	defer backend.Close()
	sub, err := backend.Subscribe(ctx, registry.Scope{Protocol: registry.GRPC, Namespace: "/grpc", Name: "hello.HelloService"})
	if err != nil { log.Fatal(err) }
	defer sub.Close()
	rows := sub.Initial().Instances
	if len(rows) != 1 { log.Fatalf("unexpected Hello instances: %+v", rows) }
	conn, err := grpc.NewClient("passthrough:///"+rows[0].Address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { log.Fatal(err) }
	defer conn.Close()
	result, err := pb.NewHelloServiceClient(conn).SayHello(ctx, &pb.SayHelloRequest{Name: "Go"}, grpc.WaitForReady(true))
	if err != nil { log.Fatal(err) }
	fmt.Println(rows[0].Address, result.GetGreeting())
}
`
	binary := linuxFixtureBinary(t, serviceDir, fixturePrivateFile(t, "consumer.go", []byte(consumer)))
	if got := fixtureDocker(t, "run", "--rm", "--network", privateNet, "-v", binary+":/client:ro", "golang:1.26.11", "/client"); got != net.JoinHostPort(privateIP, "3000")+" Hello, Go!" {
		t.Fatalf("private-network discovery/RPC got %q, expected %s:3000 and a greeting", got, privateIP)
	}
}

func TestStackGatewayAdmission(t *testing.T) {
	requireEtcdE2E(t)
	t.Run("ManagedRouteDocument", func(t *testing.T) {
		f := newRuntimeFixture(t)
		gateway := cloneFixture(t, f.root, "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d")
		if err := os.WriteFile(filepath.Join(gateway, "gateway.yaml"), []byte("server: {route_prefix: /v1}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		addr := freeAddr(t)
		f.edit(func(m *stack.Manifest) {
			m.Backends = map[string]stack.Backend{"routes": {Mode: "managed", Driver: "etcd", Members: 1}}
			m.ConfigCenter = &stack.ConfigCenter{Backend: "routes", KeyPrefix: "/dev/config/"}
			m.Gateway = &stack.Gateway{Mode: "managed", Listen: addr, Discovery: "static", ConfigFrom: stack.ConfigFrom{Type: "etcd", Backend: "routes", Key: "/dev/routes"}}
		})
		f.run(f.cli, "new", "service", "--go-module", "example.com/stack/service", "--components", "http,config-center")
		f.run(f.cli, "stack", "service", "add", "./service", "--as", "service")
		f.edit(func(m *stack.Manifest) {
			m.Services["service"].HTTP.Probe = &stack.RouteProbe{Path: "/api/service/hello?name=Goairix", Contains: "Hello, Goairix!"}
		})
		f.run(f.cli, "stack", "up", "--bootstrap")
		if status := f.run(f.cli, "--lang=en", "stack", "status"); !strings.Contains(status, "managed gateway forwarding service: verified (HTTP 200, expected upstream response)") {
			t.Fatalf("unverified gateway forwarding through /v1: %s", status)
		}
		doc := f.run("docker", "exec", f.project+"-etcd-routes-1", "etcdctl", "get", "/dev/routes", "--print-value-only")
		if !strings.Contains(doc, "route_prefix: /v1") || !strings.Contains(doc, "discovery:") || !strings.Contains(doc, "strip_prefix: true") || !strings.Contains(doc, "prefix: /api/service") {
			t.Fatalf("bad route document: %s", doc)
		}
		service := f.run("docker", "exec", f.project+"-etcd-routes-1", "etcdctl", "get", "/dev/config/service", "--print-value-only")
		if !strings.Contains(service, "max_name_runes:") || !strings.Contains(service, "host: 0.0.0.0") {
			t.Fatal("missing effective service configuration")
		}
		client := http.Client{Timeout: 5 * time.Second}
		greet := func(url string) {
			t.Helper()
			res, err := client.Get(url + "?name=Goairix")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || res.StatusCode != http.StatusOK || !strings.Contains(string(body), "Hello, Goairix!") {
				t.Fatalf("GET %s: %d %s (%v)", url, res.StatusCode, body, err)
			}
		}
		host := freeAddr(t)
		for step, publish := range []string{"", host, ""} {
			if step > 0 {
				f.edit(func(m *stack.Manifest) { m.Services["service"].HTTP.Publish = publish })
				f.run(f.cli, "stack", "up")
			}
			mapping := f.run("docker", "port", f.project+"-service")
			if publish == "" && mapping != "" {
				t.Fatalf("unexpected host mapping: %s", mapping)
			}
			if publish != "" {
				if !strings.HasSuffix(mapping, " -> "+host) {
					t.Fatalf("wrong host mapping: %s", mapping)
				}
				greet("http://" + host + "/hello")
			}
			greet("http://" + addr + "/v1/api/service/hello")
		}
		etcd := func(args ...string) string {
			return f.run("docker", append([]string{"exec", f.project + "-etcd-routes-1", "etcdctl"}, args...)...)
		}
		container := func(alias string) string {
			return f.run("docker", "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", f.project+"-"+alias)
		}
		beforeService, beforeGateway := container("service"), container("gateway")
		reject := func(reason string, args ...string) {
			t.Helper()
			out, err := localRun(f.root, nil, f.cli, append([]string{"stack"}, args...)...)
			if err == nil || !strings.Contains(out, reason) {
				t.Fatalf("stack %v: expected %q, got %s (%v)", args, reason, out, err)
			}
			if container("service") != beforeService || container("gateway") != beforeGateway {
				t.Fatal("rejected deployment replaced a running container")
			}
		}
		if err := os.WriteFile(filepath.Join(f.root, "service", "dev_revision.go"), []byte("package main\nfunc init() { println(\"new revision\") }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, item := range []struct{ alias, key, value, incomplete string }{
			{"service", "/dev/config/service", service, "app: {name: service}"},
			{"gateway", "/dev/routes", doc, "server: {}\ndiscovery: {type: static}\nroutes: []"},
		} {
			etcd("del", item.key)
			reject(item.key, "dev", item.alias)
			if etcd("get", item.key, "--print-value-only") != "" {
				t.Fatal("dev recreated deleted key")
			}
			etcd("put", item.key, item.incomplete)
			reject(item.key, "dev", item.alias)
			if got := etcd("get", item.key, "--print-value-only"); got != item.incomplete {
				t.Fatal("dev changed remote configuration")
			}
			etcd("put", item.key, item.value)
		}
		f.edit(func(m *stack.Manifest) {
			m.Services["service"].HTTP.Route.Prefix = "/api/renamed"
			m.Services["service"].HTTP.Probe.Path = "/api/renamed/hello?name=Goairix"
		})
		reject("/api/renamed", "up")
		f.edit(func(m *stack.Manifest) {
			m.Services["service"].HTTP.Route.Prefix = "/api/service"
			m.Services["service"].HTTP.Probe.Path = "/api/service/hello?name=Goairix"
		})
		file := filepath.Join(f.root, "service", "configs", "config.yaml")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err := yaml.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		h := config["server"].(map[string]any)["http"].(map[string]any)
		h["port"] = h["port"].(int) + 1
		raw, err = yaml.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		reject("discovery.static.services.service", "up")
		if got := etcd("get", "/dev/routes", "--print-value-only"); got != doc {
			t.Fatal("up overwrote gateway document")
		}
		greet("http://" + addr + "/v1/api/service/hello")

	})
	t.Run("RepeatUpAndPoolConflict", func(t *testing.T) {
		f := newRuntimeFixture(t)
		id := privateStackNetwork(t)
		netName := fixtureDocker(t, "network", "inspect", "-f", "{{.Name}}", id)
		backend := startEtcdFixture(t, "--network", netName, "--network-alias", "registry")
		addr := freeAddr(t)
		cfg := "server:\n  listen: ':8080'\ndiscovery:\n  type: etcd\n  etcd:\n    endpoints: [http://registry:2379]\n    prefix: /http\nroutes:\n  - name: service\n    service: hello\n    prefix: /api/service\n    strip_prefix: true\n    middleware: {auth: {mode: none}}\n"
		bin := linuxFixtureBinary(t, cloneFixture(t, t.TempDir(), "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d"), "./cmd/gateway")
		runFixtureContainer(t, "--network", netName, "-p", addr+":8080", "-v", bin+":/gateway:ro", "-v", fixturePrivateFile(t, "gateway.yaml", []byte(cfg))+":/gateway.yaml:ro", "golang:1.26.11", "/gateway", "-config=/gateway.yaml")
		serviceDir := filepath.Join(f.root, "hello")
		f.run(f.cli, "new", "hello", "--go-module", "example.com/stack/hello", "--components", "http,gateway,grpc-server,registry,config-center")
		f.run(f.cli, "stack", "service", "add", "./hello", "--as", "hello")
		f.edit(func(m *stack.Manifest) {
			m.Network = &stack.Network{External: netName}
			m.Backends = map[string]stack.Backend{"edge": {Mode: "external", Driver: "etcd", ClusterID: backend.ClusterID, Endpoints: []string{"http://registry:2379"}}, "internal": {Mode: "managed", Driver: "etcd", Members: 1}}
			m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{Backend: "edge", Prefix: "/http"}, GRPC: &stack.RegistryBinding{Backend: "internal", Prefix: "/grpc"}}
			m.Gateway = &stack.Gateway{Mode: "external", BaseURL: "http://" + addr, Discovery: "registry", ConfigFrom: stack.ConfigFrom{Type: "file"}, Pools: map[string]string{"hello": "dedicated"}}
			m.ConfigCenter = &stack.ConfigCenter{Backend: "internal", KeyPrefix: "/dev/config"}
			s := m.Services["hello"]
			s.ConfigKey = "/dev/config/hello"
			s.HTTP = &stack.HTTPBinding{Route: &stack.Route{Prefix: "/api/service", StripPrefix: true}}
			s.GRPC = &stack.GRPCBinding{Register: true}
			m.Services["hello"] = s
		})
		t.Cleanup(func() { f.run(f.cli, "stack", "down") })
		baseline, err := backend.Client.Get(t.Context(), "/", clientv3.WithPrefix())
		if err != nil {
			t.Fatal(err)
		}
		interruptFirstPublication(t, f)
		gatewayHello(t, addr)
		waitGatewayGreeting(t, addr, "GoairixX", "hello.max_name_runes")
		pendingPath := filepath.Join(f.root, ".goairix", "publisher-hello.json")
		readObserved := func() stack.PoolInstance {
			t.Helper()
			var record struct {
				Namespace string
				Instance  stack.PoolInstance
			}
			raw, err := os.ReadFile(pendingPath)
			if err != nil || json.Unmarshal(raw, &record) != nil || record.Namespace == "" {
				t.Fatalf("read publisher record: %s, %v", raw, err)
			}
			return record.Instance
		}
		if obs := readObserved(); obs.ID != "" || obs.Lease != 0 {
			t.Fatalf("interruption missed pending observation: %+v", obs)
		}
		// The service has already registered and served traffic without a persisted lease.
		f.run(f.cli, "stack", "up")
		gatewayHello(t, addr)
		obs := readObserved()
		checkProtocolAddresses(t, f, backend, netName, serviceDir)
		current := f.run("docker", "exec", f.project+"-etcd-internal-1", "etcdctl", "get", "/dev/config/hello", "--print-value-only")
		updated := strings.Replace(current, "max_name_runes: 7", "max_name_runes: 8", 1)
		f.run("docker", "exec", f.project+"-etcd-internal-1", "etcdctl", "put", "/dev/config/hello", updated)
		waitGatewayGreeting(t, addr, "GoairixX", "Hello, GoairixX!")
		before := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello")
		first, err := backend.Client.Get(t.Context(), "/http/hello/", clientv3.WithPrefix())
		if err != nil || len(first.Kvs) != 1 || string(first.Kvs[0].Key) != obs.Key || first.Kvs[0].Lease != obs.Lease {
			t.Fatalf("recovered lease mismatch: observed %+v, pool %v (%v)", obs, first, err)
		}
		repeatUpUnderTraffic(t, f, addr)
		if got := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello"); got != before {
			t.Fatal("recreated a healthy publisher")
		}
		next, err := backend.Client.Get(t.Context(), string(first.Kvs[0].Key))
		if err != nil || len(next.Kvs) != 1 || next.Kvs[0].Lease != first.Kvs[0].Lease {
			t.Fatal("lease changed")
		}
		// A targeted reload republishes this service on its existing network namespace.
		holder := f.project + "-ns-hello"
		holderID := f.run("docker", "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", holder)
		// A remote-bound service reloads code changes; its business settings live in etcd.
		if err := os.WriteFile(filepath.Join(serviceDir, "dev_revision.go"), []byte("package main\nfunc init() { println(\"dev revision 2\") }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		f.run(f.cli, "stack", "dev", "hello")
		if got := f.run("docker", "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", holder); got != holderID {
			t.Fatalf("dev replaced namespace holder: %s -> %s", holderID, got)
		}
		if updated := readObserved(); updated.Lease == 0 || updated.Lease == first.Kvs[0].Lease {
			t.Fatalf("target registration did not renew: %+v", updated)
		}
		checkProtocolAddresses(t, f, backend, netName, serviceDir)
		gatewayHello(t, addr)
		lease, err := backend.Client.Grant(t.Context(), 180)
		if err != nil {
			t.Fatal(err)
		}
		_, err = backend.Client.Put(t.Context(), "/http/hello/visitor", `{"service_name":"hello","id":"visitor","host":"127.0.0.1","port":1,"status":"down"}`, clientv3.WithLease(lease.ID))
		if err != nil {
			t.Fatal(err)
		}
		out, err := localRun(f.root, nil, f.cli, "stack", "up")
		if err == nil || !strings.Contains(out, "dedicated") {
			t.Fatalf("unexpected admission result: %s %v", out, err)
		}
		_, err = backend.Client.Revoke(context.Background(), lease.ID)
		if err != nil {
			t.Fatal(err)
		}
		gatewayHello(t, addr)
		f.run(f.cli, "stack", "down")
		checkHTTPPoolHistory(t, backend.Client, baseline.Header.Revision+1)
		if _, err = os.Stat(filepath.Join(f.root, ".goairix", "gateway-routes.yaml")); !os.IsNotExist(err) {
			t.Fatalf("unexpected standalone gateway routes file: %v", err)
		}
	})
}

func TestManagedGatewayLegacyLock(t *testing.T) {
	f := newRuntimeFixture(t)
	const current = "fa8822978da58fbe8ad3786a2168e13294afbb98"
	const legacy = "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d"
	upstream := cloneFixture(t, f.base, "gateway", current)
	// A local mirror exercises the real official tag without requiring a second network clone.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+upstream+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/goairix/gateway.git")
	f.edit(func(m *stack.Manifest) {
		m.Gateway = &stack.Gateway{Mode: "managed", Listen: freeAddr(t), Discovery: "static", ConfigFrom: stack.ConfigFrom{Type: "file"}}
	})
	f.run(f.cli, "stack", "up")
	checkout := filepath.Join(f.root, "gateway")
	if got := f.run("git", "-C", checkout, "rev-parse", "HEAD"); got != current {
		t.Fatal(got)
	}
	lockPath := filepath.Join(f.root, "goairix.stack.lock")
	lock, err := os.ReadFile(lockPath)
	if err != nil || !strings.Contains(string(lock), "gatewayCommit: "+current) {
		t.Fatalf("default gateway lock: %s %v", lock, err)
	}
	f.run(f.cli, "stack", "down")
	// An older stack whose checkout is absent must recover its own pinned gateway.
	if err := os.WriteFile(lockPath, []byte(strings.Replace(string(lock), current, legacy, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(checkout, filepath.Join(f.base, "first-checkout")); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "up")
	if got := f.run("git", "-C", checkout, "rev-parse", "HEAD"); got != legacy {
		t.Fatal(got)
	}
	if lock, err := os.ReadFile(lockPath); err != nil || !strings.Contains(string(lock), "gatewayCommit: "+legacy) {
		t.Fatalf("rewrote legacy gateway lock: %s %v", lock, err)
	}

	// Comments and line endings cannot opt an old stack into the official demo policy.
	configMount := func() string {
		return f.run("docker", "inspect", "--format", `{{range .Mounts}}{{if eq .Destination "/etc/gateway/gateway.yaml"}}{{.Source}}{{end}}{{end}}`, f.project+"-gateway")
	}
	before := configMount()
	source := filepath.Join(checkout, "gateway.yaml")
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	formatted := "# team checkout\r\n" + strings.ReplaceAll(string(b), "\n", "\r\n")
	if err := os.WriteFile(source, []byte(formatted), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "dev", "gateway")
	if before == "" || configMount() != before {
		t.Fatal("formatting changed the effective gateway policy")
	}
}
