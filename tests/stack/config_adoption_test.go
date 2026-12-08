package stack_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/stack"
)

func TestStackProcessConfigurationAdoption(t *testing.T) {
	requireEtcdE2E(t)
	network := privateStackNetwork(t)
	etcd := startEtcdFixture(t, "--network", network, "--network-alias", "config-etcd")
	f := newRuntimeFixture(t)
	addr := freeAddr(t)
	const gatewayKey, serviceKey = "/gateway", "/config/service"
	f.edit(func(m *stack.Manifest) {
		name := fixtureDocker(t, "network", "inspect", "--format", "{{.Name}}", network)
		m.Network = &stack.Network{External: name}
		m.Backends = map[string]stack.Backend{"config": {
			Mode: "external", Driver: "etcd", Endpoints: []string{"http://config-etcd:2379"}, ClusterID: etcd.ClusterID,
		}}
		m.ConfigCenter = &stack.ConfigCenter{Backend: "config", KeyPrefix: "/config/"}
		m.Gateway = &stack.Gateway{Mode: "managed", Listen: addr, Discovery: "static",
			ConfigFrom: stack.ConfigFrom{Type: "etcd", Backend: "config", Key: gatewayKey}}
	})
	f.run(f.cli, "new", "service", "--go-module", "example.com/stack/service", "--components", "http,config-center")
	f.run(f.cli, "stack", "service", "add", "./service", "--as", "service")
	f.run(f.cli, "stack", "up")

	get := func(key string) (int64, string) {
		t.Helper()
		reply, err := etcd.Client.Get(t.Context(), key)
		if err != nil || len(reply.Kvs) != 1 {
			t.Fatalf("read %s: %v", key, err)
		}
		return reply.Kvs[0].ModRevision, string(reply.Kvs[0].Value)
	}
	put := func(key, doc string) int64 {
		t.Helper()
		reply, err := etcd.Client.Put(t.Context(), key, doc)
		if err != nil {
			t.Fatal(err)
		}
		return reply.Header.Revision
	}
	await := func(key, state string, observed, applied int64) {
		t.Helper()
		want := fmt.Sprintf("  process configuration: %s (observed revision %d, applied revision %d, current key revision %d", state, observed, applied, observed)
		if state == "applied" {
			want += " (latest applied)"
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			status := f.run(f.cli, "--lang=en", "stack", "status")
			_, block, ok := strings.Cut(status, fmt.Sprintf("  startup configuration source: etcd key %q\n", key))
			if ok {
				for line := range strings.Lines(block) {
					if !strings.HasPrefix(line, "  ") {
						break
					}
					if strings.HasPrefix(line, want) {
						return
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing %q for %s:\n%s", want, key, status)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	gatewayRev, gatewayDoc := get(gatewayKey)
	serviceRev, serviceDoc := get(serviceKey)
	put("/unrelated", "advances only the cluster revision")
	await(gatewayKey, "applied", gatewayRev, gatewayRev)
	await(serviceKey, "applied", serviceRev, serviceRev)
	gatewayHello(t, addr)

	updated := strings.Replace(serviceDoc, "max_name_runes: 64", "max_name_runes: 3", 1)
	if updated == serviceDoc {
		t.Fatal("generated service limit missing")
	}
	f.run(f.cli, "stack", "config", "publish", "service", "--file", fixturePrivateFile(t, "service.yaml", []byte(updated)))
	hotRev, _ := get(serviceKey)
	await(serviceKey, "applied", hotRev, hotRev)
	waitGatewayGreeting(t, addr, "Goairix", "hello.max_name_runes")

	badRev := put(serviceKey, "malformed: [")
	await(serviceKey, "reload rejected", badRev, hotRev)
	waitGatewayGreeting(t, addr, "Go", "Hello, Go!")

	var gateway map[string]any
	if err := yaml.Unmarshal([]byte(gatewayDoc), &gateway); err != nil {
		t.Fatal(err)
	}
	server := gateway["server"].(map[string]any)
	server["route_prefix"] = "/v2"
	encodeGateway := func() string {
		t.Helper()
		data, err := yaml.Marshal(gateway)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	routeRev := put(gatewayKey, encodeGateway())
	await(gatewayKey, "applied", routeRev, routeRev)
	waitGatewayGreeting(t, addr+"/v2", "Go", "Hello, Go!")

	server["read_timeout"] = "43s"
	restartRev := put(gatewayKey, encodeGateway())
	await(gatewayKey, "restart required", restartRev, routeRev)
	t.Logf("gateway initial=%d hot=%d restart-required=%d, service initial=%d hot=%d rejected=%d", gatewayRev, routeRev, restartRev, serviceRev, hotRev, badRev)
}
