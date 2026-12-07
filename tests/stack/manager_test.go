package stack_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/stack"
)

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
	api := func(method, path, token string, body any, target any) int {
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
	login := func(pw string) string {
		var data struct{ Token string }
		api("POST", "auth/login", "", map[string]string{"username": "admin", "password": pw}, &data)
		return data.Token
	}
	password := func(alias string) string {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(f.root, ".goairix", "manager-"+alias, "admin-password"))
		if e != nil {
			t.Fatal(e)
		}
		return strings.TrimSpace(string(b))
	}
	if login("admin123") != "" {
		t.Fatal("upstream default password still works")
	}
	token := login(password("shared"))
	var cluster struct{ Members []struct{ Name string } }
	if token == "" || api("GET", "cluster/status", token, nil, &cluster) != 0 || len(cluster.Members) != 3 {
		t.Fatal("wrong managed cluster")
	}
	var envs []map[string]any
	if api("GET", "environments", token, nil, &envs) != 0 || len(envs) != 1 {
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
	if api("GET", "configs"+query, token, nil, &configs) != 0 || len(configs) != 1 || configs[0].Value != "hello-config" || configs[0].Key != "passport" {
		t.Fatal("config page missed the bound key")
	}
	put("shared", "/dao/dev/http/passport/one", `{"service_name":"passport","status":"up"}`)
	var groups []struct {
		ServiceName string `json:"service_name"`
	}
	if api("GET", "gateway"+query, token, nil, &groups) != 0 || len(groups) != 1 || groups[0].ServiceName != "passport" {
		t.Fatal("HTTP registry page missed the instance")
	}
	env["name"] = "my-edited-env"
	if api("PUT", "environments/"+env["id"].(string), token, env, nil) != 0 {
		t.Fatal("edit environment failed")
	}
	base = address("separate")
	separate := login(password("separate"))
	if api("GET", "cluster/status", separate, nil, &cluster) != 0 || len(cluster.Members) != 1 || cluster.Members[0].Name != "etcd-separate-1" {
		t.Fatal("frontends share a backend")
	}
	if api("GET", "environments", separate, nil, &envs) != 0 || len(envs) != 1 || envs[0]["key_prefix"] != "/other/" || envs[0]["grpc_prefix"] != "grpc/" {
		t.Fatal("incorrect separate gRPC binding")
	}
	put("separate", "/other/grpc/passport.RPC/one", `{"service_name":"passport.RPC","status":"up"}`)
	if api("GET", "grpc"+query, separate, nil, &groups) != 0 || len(groups) != 1 || groups[0].ServiceName != "passport.RPC" {
		t.Fatal("gRPC registry page missed the instance")
	}
	f.run(f.cli, "stack", "down")
	f.run(f.cli, "stack", "up")
	base = address("shared")
	if api("GET", "environments", token, nil, &envs) != 0 || len(envs) != 1 || envs[0]["name"] != "my-edited-env" {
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
