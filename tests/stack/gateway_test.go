package stack_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func gatewayHello(t *testing.T, addr string) {
	t.Helper()
	client := http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		res, err := client.Get("http://" + addr + "/api/service/hello?name=Goairix")
		if err == nil {
			b, e := io.ReadAll(res.Body)
			res.Body.Close()
			if e == nil && res.StatusCode == 200 && strings.Contains(string(b), "Goairix") && strings.Contains(string(b), "trace_id") {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("gateway %s did not forward the stripped /hello request", addr)
}

func TestStackGatewayAdmission(t *testing.T) {
	requireEtcdE2E(t)
	t.Run("ManagedRouteDocument", func(t *testing.T) {
		f := newRuntimeFixture(t)
		addr := freeAddr(t)
		f.run(f.cli, "stack", "service", "new", "hello", "--go-module", "example.com/stack/hello", "--components", "http")
		f.edit(func(m *stack.Manifest) {
			m.Backends = map[string]stack.Backend{"routes": {Mode: "managed", Driver: "etcd", Members: 1}}
			m.Gateway = &stack.Gateway{Mode: "managed", Listen: addr, Discovery: "static", RoutesFrom: stack.RoutesFrom{Type: "etcd", Backend: "routes", Key: "/dev/routes"}}
			s := m.Services["hello"]
			s.HTTP = &stack.HTTPBinding{Route: &stack.Route{Prefix: "/api/service", StripPrefix: true}}
			m.Services["hello"] = s
		})
		f.run(f.cli, "stack", "up", "--bootstrap")
		doc := f.run("docker", "exec", f.project+"-etcd-routes-1", "etcdctl", "get", "/dev/routes", "--print-value-only")
		if !strings.Contains(doc, "strip_prefix: true") || !strings.Contains(doc, "prefix: /api/service") {
			t.Fatalf("bad route document: %s", doc)
		}
		gatewayHello(t, addr)
	})
	t.Run("RepeatUpAndPoolConflict", func(t *testing.T) {
		f := newRuntimeFixture(t)
		id := privateStackNetwork(t)
		netName := fixtureDocker(t, "network", "inspect", "-f", "{{.Name}}", id)
		backend := startEtcdFixture(t, "--network", netName, "--network-alias", "registry")
		addr := freeAddr(t)
		cfg := fmt.Sprintf("server:\n  listen: ':8080'\ndiscovery:\n  type: etcd\n  etcd:\n    endpoints: [http://registry:2379]\n    prefix: /http\nroutes:\n  - name: service\n    service: hello\n    prefix: /api/service\n    strip_prefix: true\n    middleware: {auth: {mode: none}}\n")
		bin := linuxFixtureBinary(t, cloneFixture(t, t.TempDir(), "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d"), "./cmd/gateway")
		runFixtureContainer(t, "--network", netName, "-p", addr+":8080", "-v", bin+":/gateway:ro", "-v", fixturePrivateFile(t, "gateway.yaml", []byte(cfg))+":/gateway.yaml:ro", "golang:1.26.11", "/gateway", "-config=/gateway.yaml")
		f.run(f.cli, "stack", "service", "new", "hello", "--go-module", "example.com/stack/hello", "--components", "http,gateway,grpc-server,registry,config-center")
		f.edit(func(m *stack.Manifest) {
			m.Network = &stack.Network{External: netName}
			m.Backends = map[string]stack.Backend{"edge": {Mode: "external", Driver: "etcd", ClusterID: backend.ClusterID, Endpoints: []string{"http://registry:2379"}}, "internal": {Mode: "managed", Driver: "etcd", Members: 1}}
			m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{Backend: "edge", Prefix: "/http"}, GRPC: &stack.RegistryBinding{Backend: "internal", Prefix: "/grpc"}}
			m.Gateway = &stack.Gateway{Mode: "external", BaseURL: "http://" + addr, Discovery: "registry", RoutesFrom: stack.RoutesFrom{Type: "file"}, Pools: map[string]string{"hello": "dedicated"}}
			m.ConfigCenter = &stack.ConfigCenter{Backend: "internal", KeyPrefix: "/dev/config"}
			s := m.Services["hello"]
			s.ConfigKey = "/dev/config/hello"
			s.HTTP = &stack.HTTPBinding{Route: &stack.Route{Prefix: "/api/service", StripPrefix: true}}
			s.GRPC = &stack.GRPCBinding{Register: true}
			m.Services["hello"] = s
		})
		t.Cleanup(func() { f.run(f.cli, "stack", "down") })
		f.run(f.cli, "stack", "up", "--bootstrap")
		gatewayHello(t, addr)
		before := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello")
		first, err := backend.Client.Get(t.Context(), "/http/hello/", clientv3.WithPrefix())
		if err != nil || len(first.Kvs) != 1 {
			t.Fatal(err)
		}
		f.run(f.cli, "stack", "up")
		gatewayHello(t, addr)
		if got := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-hello"); got != before {
			t.Fatal("recreated a healthy publisher")
		}
		next, err := backend.Client.Get(t.Context(), string(first.Kvs[0].Key))
		if err != nil || len(next.Kvs) != 1 || next.Kvs[0].Lease != first.Kvs[0].Lease {
			t.Fatal("lease changed")
		}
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
		if _, err = os.Stat(filepath.Join(f.root, ".goairix", "gateway-routes.yaml")); err != nil {
			t.Fatal(err)
		}
	})
}
