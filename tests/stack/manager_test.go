package stack_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
)

func managerAPI(t *testing.T, base, method, path, token string, body, target any) int {
	t.Helper()
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	req, e := http.NewRequest(method, base+"/api/v1/"+path, bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 5 * time.Second}
	res, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = res.Body.Close() }()
	var v struct {
		Code *int
		Data json.RawMessage
	}
	if e = json.NewDecoder(res.Body).Decode(&v); e != nil || v.Code == nil {
		t.Fatalf("invalid manager %s response (%d)", path, res.StatusCode)
	}
	if *v.Code == 0 && target != nil {
		if e = json.Unmarshal(v.Data, target); e != nil {
			t.Fatal(e)
		}
	}
	return *v.Code
}

func managerLogin(t *testing.T, base, pw string) string {
	t.Helper()
	var data struct{ Token string }
	managerAPI(t, base, "POST", "auth/login", "", map[string]string{"username": "admin", "password": pw}, &data)
	return data.Token
}

func (f runtimeFixture) managerPassword(alias string) string {
	f.t.Helper()
	b, e := os.ReadFile(filepath.Join(f.root, ".goairix", "manager-"+alias, "admin-password"))
	if e != nil {
		f.t.Fatal(e)
	}
	return strings.TrimSpace(string(b))
}

// Exercise the published frontend, including its proxy to the selected backend.
func TestStackEtcdManager(t *testing.T) {
	f := newRuntimeFixture(t)
	f.edit(func(m *stack.Manifest) {
		m.Backends = map[string]stack.Backend{"shared": {Mode: "managed", Driver: "etcd", Members: 3}, "separate": {Mode: "managed", Driver: "etcd", Members: 1}}
		m.ConfigCenter = &stack.ConfigCenter{Backend: "shared", KeyPrefix: "/dao/dev/config"}
		m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{Backend: "shared", Prefix: "/dao/dev/http"}, GRPC: &stack.RegistryBinding{Backend: "separate", Prefix: "/other/grpc"}}
	})
	// A port conflict occurs after the seed is prepared but before any manager
	// is handed to the user. The successful retry must use the corrected prefix.
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	f.edit(func(m *stack.Manifest) {
		m.ConfigCenter.KeyPrefix = "/old/config"
		m.Gateway = &stack.Gateway{Mode: "managed", Listen: busy.Addr().String(), Discovery: "static", ConfigFrom: stack.ConfigFrom{Type: "file"}}
	})
	if out, err := localRun(f.root, nil, f.cli, "stack", "up", "--bootstrap"); err == nil || !strings.Contains(out, "port") {
		t.Fatalf("expected port conflict: %s %v", out, err)
	}
	f.edit(func(m *stack.Manifest) { m.ConfigCenter.KeyPrefix = "/dao/dev/config"; m.Gateway = nil })
	f.run(f.cli, "stack", "up", "--bootstrap")
	status := f.run(f.cli, "stack", "status")
	address := func(alias string) string {
		t.Helper()
		addr := f.run("docker", "port", f.project+"-manager-"+alias+"-web", "80/tcp")
		if !strings.HasPrefix(addr, "127.0.0.1:") {
			t.Fatalf("unexpected listener %s", addr)
		}
		return "http://" + addr
	}
	base := address("shared")
	if !strings.Contains(status, base) {
		t.Fatal("status missing management URL")
	}
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(base)
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || !bytes.Contains(page, []byte("<html")) {
		t.Fatal("frontend unavailable")
	}
	if managerLogin(t, base, "admin123") != "" {
		t.Fatal("upstream default password still works")
	}
	token := managerLogin(t, base, f.managerPassword("shared"))
	var cluster struct{ Members []struct{ Name string } }
	if token == "" || managerAPI(t, base, "GET", "cluster/status", token, nil, &cluster) != 0 || len(cluster.Members) != 3 {
		t.Fatal("wrong managed cluster")
	}
	var envs []map[string]any
	if managerAPI(t, base, "GET", "environments", token, nil, &envs) != 0 || len(envs) != 1 {
		t.Fatal("missing seeded environment")
	}
	env := envs[0]
	if env["key_prefix"] != "/dao/dev/" || env["config_prefix"] != "config/" || env["gateway_prefix"] != "http/" {
		t.Fatalf("incorrect bindings: %v", env)
	}
	// Verify the upstream pages consume the actual keys in each stack namespace.
	query := "?env=" + env["name"].(string)
	put := func(member, key, value string) {
		f.run("docker", "exec", f.project+"-etcd-"+member+"-1", "etcdctl", "put", key, value)
	}
	put("shared", "/dao/dev/config/passport", "hello-config")
	var configs []struct{ Key, Value string }
	if managerAPI(t, base, "GET", "configs"+query, token, nil, &configs) != 0 || len(configs) != 1 || configs[0].Value != "hello-config" || configs[0].Key != "passport" {
		t.Fatal("config page missed the bound key")
	}
	put("shared", "/dao/dev/http/passport/one", `{"service_name":"passport","status":"up"}`)
	var groups []struct {
		ServiceName string `json:"service_name"`
	}
	if managerAPI(t, base, "GET", "gateway"+query, token, nil, &groups) != 0 || len(groups) != 1 || groups[0].ServiceName != "passport" {
		t.Fatal("HTTP registry page missed the instance")
	}
	env["name"] = "my-edited-env"
	if managerAPI(t, base, "PUT", "environments/"+env["id"].(string), token, env, nil) != 0 {
		t.Fatal("edit environment failed")
	}
	base = address("separate")
	separate := managerLogin(t, base, f.managerPassword("separate"))
	if managerAPI(t, base, "GET", "cluster/status", separate, nil, &cluster) != 0 || len(cluster.Members) != 1 || cluster.Members[0].Name != "etcd-separate-1" {
		t.Fatal("frontends share a backend")
	}
	if managerAPI(t, base, "GET", "environments", separate, nil, &envs) != 0 || len(envs) != 1 || envs[0]["key_prefix"] != "/other/" || envs[0]["grpc_prefix"] != "grpc/" {
		t.Fatal("incorrect separate gRPC binding")
	}
	put("separate", "/other/grpc/passport.RPC/one", `{"service_name":"passport.RPC","status":"up"}`)
	if managerAPI(t, base, "GET", "grpc"+query, separate, nil, &groups) != 0 || len(groups) != 1 || groups[0].ServiceName != "passport.RPC" {
		t.Fatal("gRPC registry page missed the instance")
	}
	f.run(f.cli, "stack", "down")
	f.run(f.cli, "stack", "up")
	base = address("shared")
	if managerAPI(t, base, "GET", "environments", token, nil, &envs) != 0 || len(envs) != 1 || envs[0]["name"] != "my-edited-env" {
		t.Fatal("restart lost the session or reseeded the environment")
	}
}

func TestStackUpRejectsExitedManager(t *testing.T) {
	f := newRuntimeFixture(t)
	f.edit(func(m *stack.Manifest) {
		m.Backends = map[string]stack.Backend{"shared": {Mode: "managed", Driver: "etcd", Members: 1}}
	})
	f.run(f.cli, "stack", "up", "--bootstrap")
	f.run(f.cli, "stack", "down")
	db := filepath.Join(f.root, ".goairix", "manager-shared", "db", "data.db")
	if err := os.WriteFile(db, []byte("invalid database fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "etcd-manager shared") {
		t.Fatalf("expected manager readiness error: %v %s", err, out)
	}
}

func TestStackManagerAvailableAfterConfigFailure(t *testing.T) {
	f := newRuntimeFixture(t)
	f.edit(func(m *stack.Manifest) {
		m.Backends = map[string]stack.Backend{"shared": {Driver: "etcd", Mode: "managed", Members: 1}}
		m.ConfigCenter = &stack.ConfigCenter{Backend: "shared", KeyPrefix: "/config"}
	})
	if err := stack.ApplyNewService(t.Context(), f.root, "orders", "example.com/orders", "", []string{"http", "config-center"}, nil,
		func([]stack.LocalSDK) (string, error) { return f.run("go", "env", "GOROOT"), nil }, false); err != nil {
		t.Fatal(err)
	}

	// Install an operator document as soon as the first member reports its roster.
	// No earlier successful up has left usable endpoints in the runtime record.
	bin := t.TempDir()
	realDocker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	const intercept = `#!/bin/sh
"$REAL_DOCKER" "$@" || exit $?
case "$*" in
    "exec $MEMBER etcdctl "*" member list") "$REAL_DOCKER" exec "$MEMBER" etcdctl put /config/orders "$OPERATOR_DOC" >/dev/null ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(intercept), 0700); err != nil {
		t.Fatal(err)
	}
	member := f.project + "-etcd-shared-1"
	const operatorDoc = "operator_note: keep-this-edit"
	env := []string{"REAL_DOCKER=" + realDocker, "MEMBER=" + member, "OPERATOR_DOC=" + operatorDoc, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	out, err := localRun(f.root, env, f.cli, "--lang=zh", "stack", "up", "--bootstrap")
	if err == nil || !strings.Contains(out, "/config/orders") {
		t.Fatalf("expected admission to reject the remote document: %v %s", err, out)
	}
	get := func() string {
		return f.run("docker", "exec", member, "etcdctl", "get", "/config/orders", "--print-value-only")
	}
	if got := get(); got != operatorDoc {
		t.Fatal("failed admission replaced the operator document")
	}
	if got := f.run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+f.project, "--filter", "label=com.docker.compose.service=orders"); got != "" {
		t.Fatal("orders container created despite failed admission")
	}
	status := f.run(f.cli, "--lang=en", "stack", "status")
	addr := f.run("docker", "port", f.project+"-manager-shared-web", "80/tcp")
	if !strings.HasPrefix(addr, "127.0.0.1:") || !strings.Contains(status, "http://"+addr) {
		t.Fatalf("missing recovery UI in status: %s", status)
	}
	base := "http://" + addr
	token := managerLogin(t, base, f.managerPassword("shared"))
	var configs []struct{ Key, Value string }
	if token == "" || managerAPI(t, base, "GET", "configs?env="+strings.TrimPrefix(f.project, "goairix-"), token, nil, &configs) != 0 ||
		len(configs) != 1 || configs[0].Key != "orders" || configs[0].Value != operatorDoc {
		t.Fatal("manager could not read the operator document for repair")
	}
	for _, want := range []string{"goairix stack config render orders --out", "合并", "goairix stack config publish orders --file", "goairix stack up"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing recovery instruction %q: %s", want, out)
		}
	}

	identity := func() string {
		return f.run("docker", "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", member,
			f.project+"-manager-shared-api", f.project+"-manager-shared-web")
	}
	before := identity()
	file := filepath.Join(f.base, "repair.yaml")
	f.run(f.cli, "stack", "config", "render", "orders", "--out", file)
	doc, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(doc, []byte("\n"+operatorDoc+"\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "config", "publish", "orders", "--file", file)
	f.run(f.cli, "stack", "up")
	if running := f.run("docker", "inspect", "--format", "{{.State.Running}}", f.project+"-orders"); running != "true" || !strings.Contains(get(), operatorDoc) {
		t.Fatal("retry failed to resume deployment with the repaired document")
	}
	if identity() != before {
		t.Fatal("retry restarted etcd or its manager")
	}
}
