package stack_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
	clientv3 "go.etcd.io/etcd/client/v3"
)

const publicOrder = "15dc60f9438c4b40401999414df1427f2cb07e17"
const publicUser = "bff21ace77c55439251df23173f6b67a9d944940"
const rabbitImage = "rabbitmq@sha256:c71e1fed771e837b535e8dc6f54f09b6048190b71e85003d02afc07e6542f0df"

type helloResult struct {
	Code    int
	Message string
	Trace   string `json:"trace_id"`
	Data    struct {
		ServedBy string `json:"served_by"`
	}
}

func awaitExample(t *testing.T, what string, check func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		var done bool
		done, err = check()
		if done {
			return
		}
		time.Sleep(400 * time.Millisecond)
	}
	t.Fatalf("%s failed: %v", what, err)
}

func awaitHello(t *testing.T, address, name string, code int) helloResult {
	t.Helper()
	var result helloResult
	client := http.Client{Timeout: 2 * time.Second}
	awaitExample(t, "hello response", func() (bool, error) {
		resp, err := client.Get("http://" + address + "/api/order/hello?name=" + url.QueryEscape(name))
		if err != nil {
			return false, err
		}
		defer func() { _ = resp.Body.Close() }()
		result = helloResult{}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return false, err
		}
		if resp.StatusCode != http.StatusOK || result.Code != code || result.Trace == "" || code == 200 && result.Data.ServedBy == "" {
			return false, fmt.Errorf("HTTP %d: %+v", resp.StatusCode, result)
		}
		return true, nil
	})
	return result
}

func TestStackExamples(t *testing.T) {
	requireEtcdE2E(t)
	etcd := securedEtcd(t)
	network := fixtureDocker(t, "network", "inspect", "--format", "{{.Name}}", etcd.Network)
	secret := rand.Text()
	rabbitEnv := fixtureEnvFile(t, map[string]string{"RABBITMQ_DEFAULT_USER": "example", "RABBITMQ_DEFAULT_PASS": secret, "RABBITMQ_DEFAULT_VHOST": "shop"})
	rabbit := runFixtureContainer(t, "--tmpfs", "/var/lib/rabbitmq:rw,uid=100,gid=101,mode=0700", "--network", network, "--network-alias", "broker", "--env-file", rabbitEnv, rabbitImage)
	awaitExample(t, "RabbitMQ readiness", func() (bool, error) {
		out, err := localRun("", nil, "docker", "exec", "--user", "rabbitmq", rabbit, "rabbitmq-diagnostics", "-q", "check_port_connectivity")
		if err != nil {
			return false, fmt.Errorf("broker: %w: %s", err, out)
		}
		return true, nil
	})
	f := newRuntimeFixture(t)
	cli := func(args ...string) string {
		t.Helper()
		t.Log("stack", args[0])
		return f.run(f.cli, append([]string{"stack"}, args...)...)
	}
	// The independent generated project is verified before enabling only the two published services.
	cli("service", "new", "inventory", "--go-module", "example.com/shop/inventory", "--components", "http")
	f.edit(func(m *stack.Manifest) { delete(m.Services, "inventory") })
	order := cloneFixture(t, f.base, "example-order", publicOrder)
	user := cloneFixture(t, f.base, "example-user", publicUser)
	for repo, rev := range map[string]string{order: publicOrder, user: publicUser} {
		if got := f.run("git", "-C", repo, "rev-parse", "HEAD"); got != rev {
			t.Fatalf("fixture source %s", got)
		}
	}
	// An untracked custom baseline exercises adoption of a dirty checkout.
	original, err := os.ReadFile(filepath.Join(order, "configs", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	baseline := strings.Replace(string(original), "max_name_runes: 64", "max_name_runes: 3", 1)
	if baseline == string(original) {
		t.Fatal("expected public order baseline")
	}
	if err := os.WriteFile(filepath.Join(order, "configs", "stack-fixture.yaml"), []byte(baseline), 0640); err != nil {
		t.Fatal(err)
	}
	status := func(path string) string {
		return f.run("git", "-C", path, "status", "--porcelain=v1", "--untracked-files=all")
	}
	oldOrder, oldUser := status(order), status(user)
	local := filepath.Join(f.root, "local")
	if err := os.MkdirAll(local, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(etcd.CAPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "ca.crt"), data, 0644); err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("MQ_AMQP_HOST=broker\nMQ_AMQP_PORT=5672\nMQ_AMQP_USERNAME=example\nMQ_AMQP_PASSWORD=%s\nMQ_AMQP_VHOST=shop\nMQ_PREFIX=%s\nMONITOR_ENABLED=false\n", secret, f.project)
	if err := os.WriteFile(filepath.Join(local, "services.env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	f.edit(func(m *stack.Manifest) {
		m.Network = &stack.Network{External: network}
		m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "external", Endpoints: []string{"https://" + etcd.Name + ":2379"}, ClusterID: etcd.ClusterID, TLS: stack.TLS{CAFile: "local/ca.crt"}}}
		m.ConfigCenter = &stack.ConfigCenter{Backend: "shared", KeyPrefix: "/config", Auth: etcd.Roles["config"], PublishAuth: etcd.Roles["publisher"]}
		m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{Backend: "shared", Prefix: "/examples/http", Auth: etcd.Roles["httpwrite"], ReadAuth: etcd.Roles["httpread"]}, GRPC: &stack.RegistryBinding{Backend: "shared", Prefix: "/examples/grpc", Auth: etcd.Roles["grpcwrite"], ReadAuth: etcd.Roles["grpcread"]}}
		m.Gateway = &stack.Gateway{Mode: "managed", Listen: addr, ConfigFrom: stack.ConfigFrom{Type: "file"}, Discovery: "registry"}
	})
	cli("service", "add", order, "--as", "order")
	cli("service", "add", user, "--as", "user")
	f.edit(func(m *stack.Manifest) {
		o := m.Services["order"]
		o.ConfigFile = "configs/stack-fixture.yaml"
		o.EnvFile = "local/services.env"
		o.GRPCClients = map[string]stack.GRPCTarget{"user": {Mode: "discovery", ServiceName: "example-user.HelloService"}}
		m.Services["order"] = o
		u := m.Services["user"]
		// This fixture grants the config reader only /config/order. User uses its local config.
		if u.ConfigKey != "/config/user" {
			t.Fatalf("unexpected default config key for user: %q", u.ConfigKey)
		}
		u.ConfigKey = ""
		u.EnvFile = o.EnvFile
		m.Services["user"] = u
	})
	plan := cli("plan")
	if !strings.Contains(plan, "example-order") || !strings.Contains(plan, "example-user") {
		t.Fatal(plan)
	}
	cli("up")
	renderOrder := func(name string) (string, []byte) {
		t.Helper()
		file := filepath.Join(local, name+".yaml")
		cli("config", "render", "order", "--out", file)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return file, data
	}
	config, rendered := renderOrder("initial")
	resp, err := etcd.Admin.Get(t.Context(), "/config/order")
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Kvs) != 1 || !bytes.Equal(resp.Kvs[0].Value, rendered) {
		t.Fatal("external key was not initialized with the complete rendered order configuration")
	}
	awaitHello(t, addr, "1234", 0)
	awaitHello(t, addr, "Go", 200)
	publishOrder := func(file string, data []byte) {
		t.Helper()
		updated := bytes.Replace(data, []byte("max_name_runes: 3\n"), []byte("max_name_runes: 64\n"), 1)
		if bytes.Equal(updated, data) {
			t.Fatal("rendered order configuration is missing the selected business limit")
		}
		if err := os.WriteFile(file, updated, 0600); err != nil {
			t.Fatal(err)
		}
		cli("config", "publish", "order", "--file", file)
	}
	publishOrder(config, rendered)
	result := awaitHello(t, addr, "Goairix", 200)
	t.Logf("order=%s user=%s etcd=%s rabbitmq=%s cluster=%s served_by=%s trace=%s", publicOrder, publicUser, fixtureImage, rabbitImage, etcd.ClusterID, result.Data.ServedBy, result.Trace)
	awaitExample(t, "correlated user RPC and AMQP event", func() (bool, error) {
		out, err := localRun("", nil, "docker", "logs", f.project+"-user")
		if err != nil {
			return false, err
		}
		rpc, event := false, false
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, result.Trace) && strings.Contains(line, result.Data.ServedBy) {
				rpc = rpc || strings.Contains(line, "hello served")
				event = event || strings.Contains(line, "hello event consumed")
			}
		}
		return rpc && event, fmt.Errorf("trace %s, RPC=%t, event=%t", result.Trace, rpc, event)
	})
	registry := func(prefix string, found bool) {
		t.Helper()
		awaitExample(t, "registry "+prefix, func() (bool, error) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			r, err := etcd.Admin.Get(ctx, prefix, clientv3.WithPrefix())
			if err != nil {
				return false, err
			}
			return (r.Count > 0) == found, fmt.Errorf("found %d", r.Count)
		})
	}
	registry("/examples/http/example-order/", true)
	registry("/examples/grpc/example-user.HelloService/", true)
	registry("/examples/grpc/example-order", false)
	f.run("docker", "pause", f.project+"-user")
	paused := cli("status")
	f.run("docker", "unpause", f.project+"-user")
	if !strings.Contains(paused, "paused") || !strings.Contains(paused, "message consumer:") {
		t.Fatalf("status of paused consumer: %s", paused)
	}
	f.edit(func(m *stack.Manifest) { m.ConfigCenter.Auth = etcd.Roles["single"] })
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(strings.ToLower(out), "permission") {
		t.Fatalf("expected denied config read; got %v: %s", err, out)
	}
	f.edit(func(m *stack.Manifest) {
		m.ConfigCenter.Auth = etcd.Roles["config"]
		o := m.Services["order"]
		o.GRPCClients["user"] = stack.GRPCTarget{Mode: "fixed", Address: "user:19091"}
		m.Services["order"] = o
		u := m.Services["user"]
		u.GRPC = &stack.GRPCBinding{Register: false}
		m.Services["user"] = u
	})
	publishOrder(renderOrder("fixed"))
	cli("up")
	awaitHello(t, addr, "Fixed", 200)
	registry("/examples/http/example-order/", true)
	registry("/examples/grpc/example-user.HelloService/", false)
	f.edit(func(m *stack.Manifest) { m.Gateway.Discovery = "static" })
	publishOrder(renderOrder("static"))
	cli("up")
	awaitHello(t, addr, "Static", 200)
	registry("/examples/http/example-order/", false)
	registry("/examples/grpc/example-user.HelloService/", false)
	cli("down")
	if status(order) != oldOrder || status(user) != oldUser {
		t.Fatal("stack modified a public checkout")
	}
}
