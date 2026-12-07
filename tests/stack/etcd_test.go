package stack_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

const fixtureImage = "quay.io/coreos/etcd@sha256:a3ccd299377af4b9968d8cbaaf9722fe354297f11908f74a846075e1e5f4ee89"

func requireEtcdE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("GOAIRIX_STACK_E2E") != "1" {
		t.Skip("set GOAIRIX_STACK_E2E=1 for disposable Docker fixtures")
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Fatal(err)
	}
}
func fixtureDocker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", args[0], err, out)
	}
	return strings.TrimSpace(string(out))
}

type etcdFixture struct {
	URL, ClusterID, Container string
	Client                    *clientv3.Client
}

func startEtcdFixture(t *testing.T, extra ...string) etcdFixture {
	t.Helper()
	token := fmt.Sprintf("stack-e2e-%d", time.Now().UnixNano())
	args := []string{"run", "-d", "-p", "127.0.0.1::2379"}
	args = append(args, extra...)
	args = append(args, fixtureImage, "etcd", "--listen-client-urls=http://0.0.0.0:2379", "--advertise-client-urls=http://127.0.0.1:2379", "--initial-cluster-token="+token)
	id := fixtureDocker(t, args...)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-fv", id).CombinedOutput(); err != nil {
			t.Errorf("fixture cleanup: %v: %s", err, out)
		}
	})
	addr := fixtureDocker(t, "port", id, "2379/tcp")
	if _, _, err := net.SplitHostPort(addr); err != nil {
		t.Fatal(err)
	}
	url := "http://" + addr
	c, err := clientv3.New(clientv3.Config{Endpoints: []string{url}, DialTimeout: time.Second, Logger: zap.NewNop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	resp, err := c.Get(ctx, "/fixture/ready")
	if err != nil {
		t.Fatal(err)
	}
	return etcdFixture{url, fmt.Sprintf("%x", resp.Header.ClusterId), id, c}
}

func TestStackEtcdEndpoints(t *testing.T) {
	requireEtcdE2E(t)
	t.Run("RealConsumers", realEtcdConsumers)
	a, b := startEtcdFixture(t), startEtcdFixture(t)
	for _, eps := range [][]string{{a.URL, a.URL, b.URL}, {b.URL, a.URL, a.URL}, {a.URL, b.URL, a.URL}} {
		r := wire.Request{Operation: "verify", Endpoints: eps, ClusterID: a.ClusterID, Key: "/config/missing"}
		_, err := wire.Execute(t.Context(), r)
		if err == nil || !strings.Contains(err.Error(), b.URL) || !strings.Contains(err.Error(), b.ClusterID) {
			t.Fatalf("wrong cluster: %v", err)
		}
	}
	req := wire.Request{Operation: "verify", Endpoints: []string{a.URL}, ClusterID: a.ClusterID, Key: "/config/missing"}
	got, err := wire.Execute(t.Context(), req)
	if err != nil || len(got.Endpoints) != 1 || got.Endpoints[0].Found {
		t.Fatalf("missing key: %+v %v", got, err)
	}
	req.Endpoints = []string{"https://127.0.0.1:1"}
	req.CA = []byte("invalid")
	if _, err := wire.Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "CA") {
		t.Fatal(err)
	}
	req.CA = nil
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := wire.Execute(ctx, req); err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// tlsFixture creates every account before enabling RBAC on a new private cluster.
type tlsFixture struct {
	Network, Name, CAPath, ClusterID string
	Admin                            *clientv3.Client
	Roles                            map[string]stack.Auth
}

func privateStackNetwork(t *testing.T) string {
	t.Helper()
	id := fixtureDocker(t, "network", "create", fmt.Sprintf("goairix-fixture-%d", time.Now().UnixNano()))
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "network", "rm", id).CombinedOutput(); err != nil {
			t.Errorf("network cleanup: %s", out)
		}
	})
	return id
}
func runFixtureContainer(t *testing.T, args ...string) string {
	t.Helper()
	id := fixtureDocker(t, append([]string{"run", "-d"}, args...)...)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-fv", id).CombinedOutput(); err != nil {
			t.Errorf("container cleanup: %s", out)
		}
	})
	return id
}

func securedEtcd(t *testing.T) tlsFixture {
	t.Helper()
	f := tlsFixture{Network: privateStackNetwork(t), Name: "fixture-etcd", Roles: map[string]stack.Auth{}}
	dir := t.TempDir()
	caCert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "goairix fixture CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	ca, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caCert, caCert, &ca.PublicKey, ca)
	if err != nil {
		t.Fatal(err)
	}
	server, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: f.Name}, DNSNames: []string{f.Name}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: caCert.NotBefore, NotAfter: caCert.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &server.PublicKey, ca)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalECPrivateKey(server)
	if err != nil {
		t.Fatal(err)
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	f.CAPath = filepath.Join(dir, "ca.crt")
	for file, data := range map[string][]byte{f.CAPath: cert, filepath.Join(dir, "server.crt"): pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), filepath.Join(dir, "server.key"): pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private})} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	id := runFixtureContainer(t, "--network", f.Network, "--network-alias", f.Name, "-p", "127.0.0.1::2379", "-v", dir+":/certs:ro", fixtureImage, "etcd", "--listen-client-urls=https://0.0.0.0:2379", "--advertise-client-urls=https://fixture-etcd:2379", "--cert-file=/certs/server.crt", "--key-file=/certs/server.key", "--initial-cluster-token="+rand.Text())
	addr := fixtureDocker(t, "port", id, "2379/tcp")
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(cert)
	cfg := clientv3.Config{Endpoints: []string{"https://" + addr}, TLS: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, DialTimeout: 3 * time.Second, Logger: zap.NewNop()}
	c, err := clientv3.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	resp, err := c.Get(ctx, "/ready")
	if err != nil {
		t.Fatal(err)
	}
	f.ClusterID = fmt.Sprintf("%x", resp.Header.ClusterId)
	const read = clientv3.PermissionType(clientv3.PermRead)
	const rw = clientv3.PermissionType(clientv3.PermReadWrite)
	for _, r := range []struct {
		name, key string
		perm      clientv3.PermissionType
		prefix    bool
	}{
		{"root", "", rw, false}, {"config", "/config/order", read, false}, {"publisher", "/config/order", rw, false},
		{"httpwrite", "/examples/http/", rw, true}, {"httpread", "/examples/http/", read, true}, {"grpcwrite", "/examples/grpc/", rw, true}, {"grpcread", "/examples/grpc/", read, true}, {"single", "/examples/http/example-order/one", read, false},
	} {
		pass := rand.Text()
		a := stack.Auth{UsernameEnv: "FIXTURE_" + strings.ToUpper(r.name) + "_USER", PasswordEnv: "FIXTURE_" + strings.ToUpper(r.name) + "_PASS"}
		t.Setenv(a.UsernameEnv, r.name)
		t.Setenv(a.PasswordEnv, pass)
		f.Roles[r.name] = a
		if _, err := c.UserAdd(ctx, r.name, pass); err != nil {
			t.Fatal(err)
		}
		if _, err := c.RoleAdd(ctx, r.name); err != nil {
			t.Fatal(err)
		}
		if _, err := c.UserGrantRole(ctx, r.name, r.name); err != nil {
			t.Fatal(err)
		}
		if r.key != "" {
			end := ""
			if r.prefix {
				end = clientv3.GetPrefixRangeEnd(r.key)
			}
			if _, err := c.RoleGrantPermission(ctx, r.name, r.key, end, r.perm); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := c.AuthEnable(ctx); err != nil {
		t.Fatal(err)
	}
	cfg.Username = "root"
	cfg.Password = os.Getenv(f.Roles["root"].PasswordEnv)
	f.Admin, err = clientv3.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Admin.Close() })
	return f
}

func cloneFixture(t *testing.T, dir, name, rev string) string {
	t.Helper()
	sibling, _ := filepath.Abs(filepath.Join("..", "..", "..", name))
	source := "https://github.com/goairix/" + name + ".git"
	if _, err := os.Stat(filepath.Join(sibling, ".git")); err == nil {
		source = sibling
	}
	dest := filepath.Join(dir, name)
	cmds := [][]string{{"clone", "--quiet", "--no-checkout", source, dest}, {"-C", dest, "checkout", "--quiet", "--detach", rev}}
	for _, args := range cmds {
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("fixture checkout: %v %s", err, out)
		}
	}
	return dest
}

func linuxFixtureBinary(t *testing.T, dir, target string) string {
	t.Helper()
	arch := fixtureDocker(t, "version", "--format", "{{.Server.Arch}}")
	outpath := filepath.Join(t.TempDir(), "binary")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-trimpath", "-p", "5", "-o", outpath, target)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "GOWORK=off", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture build: %v %s", err, out)
	}
	return outpath
}

func fixtureHelperImage(t *testing.T) string {
	t.Helper()
	bin := linuxFixtureBinary(t, filepath.Join("..", ".."), "./internal/stack/helper")
	dir := filepath.Dir(bin)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCOPY binary /probe\nENTRYPOINT [\"/probe\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// A unique tag lets the test remove only the image it built, even under concurrent tests.
	tag := fmt.Sprintf("goairix-etcd-fixture:%d", time.Now().UnixNano())
	fixtureDocker(t, "build", "--quiet", "-t", tag, dir)
	t.Cleanup(func() {
		if _, err := exec.Command("docker", "image", "rm", tag).CombinedOutput(); err != nil {
			t.Errorf("helper cleanup: %v", err)
		}
	})
	return tag
}

func fixturePrivateFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}
func fixtureEnvFile(t *testing.T, env map[string]string) string {
	t.Helper()
	var text strings.Builder
	for _, key := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(&text, "%s=%s\n", key, env[key])
	}
	return fixturePrivateFile(t, "runtime.env", []byte(text.String()))
}

func realEtcdConsumers(t *testing.T) {
	f := securedEtcd(t)
	root := t.TempDir()
	order := cloneFixture(t, root, "example-order", "15dc60f9438c4b40401999414df1427f2cb07e17")
	user := cloneFixture(t, root, "example-user", "bff21ace77c55439251df23173f6b67a9d944940")
	gateway := cloneFixture(t, root, "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d")
	root = filepath.Join(root, "deployment")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	eps := []string{"https://" + f.Name + ":2379"}
	m := stack.Manifest{SchemaVersion: 1, Name: "private-demo", Network: &stack.Network{External: f.Network}, Backends: map[string]stack.Backend{"shared": {Mode: "external", Driver: "etcd", ClusterID: f.ClusterID, Endpoints: eps, TLS: stack.TLS{CAFile: f.CAPath}}},
		ConfigCenter: &stack.ConfigCenter{Backend: "shared", KeyPrefix: "/config", Auth: f.Roles["config"], PublishAuth: f.Roles["publisher"]},
		Registry:     &stack.Registry{HTTP: &stack.RegistryBinding{Backend: "shared", Prefix: "/examples/http", Auth: f.Roles["httpwrite"], ReadAuth: f.Roles["httpread"]}, GRPC: &stack.RegistryBinding{Backend: "shared", Prefix: "/examples/grpc", Auth: f.Roles["grpcwrite"], ReadAuth: f.Roles["grpcread"]}},
		Gateway:      &stack.Gateway{Mode: "external", Discovery: "registry", BaseURL: "http://gateway:8080", ConfigFrom: stack.ConfigFrom{Type: "file"}, Pools: map[string]string{"example-order": "dedicated"}},
		Services:     map[string]stack.Service{"user": {Path: user, GRPC: &stack.GRPCBinding{Register: true}}, "order": {Path: order, ConfigKey: "/config/order", HTTP: &stack.HTTPBinding{Route: &stack.Route{Prefix: "/api/order", StripPrefix: true}}, GRPCClients: map[string]stack.GRPCTarget{"user": {Mode: "discovery", ServiceName: "example-user.HelloService"}}}}}
	plan, err := stack.BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	rt := stack.EtcdRuntime{Network: f.Network, HelperImage: fixtureHelperImage(t)}
	if err := stack.SeedStackDocuments(t.Context(), root, plan, rt); err != nil {
		t.Fatal(err)
	}
	// Existing keys only require the reader, even if publish credentials are unavailable.
	writerPass := os.Getenv(f.Roles["publisher"].PasswordEnv)
	t.Setenv(f.Roles["publisher"].PasswordEnv, "")
	if err := stack.SeedStackDocuments(t.Context(), root, plan, rt); err != nil {
		t.Fatal(err)
	}
	t.Setenv(f.Roles["publisher"].PasswordEnv, writerPass)
	brokerPass := rand.Text()
	broker := runFixtureContainer(t, "-p", "127.0.0.1::5672", "--network", f.Network, "--network-alias", "fixture-broker", "--env-file", fixtureEnvFile(t, map[string]string{"RABBITMQ_DEFAULT_USER": "fixture", "RABBITMQ_DEFAULT_PASS": brokerPass}), "rabbitmq@sha256:c71e1fed771e837b535e8dc6f54f09b6048190b71e85003d02afc07e6542f0df")
	ready, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	brokerAddr := fixtureDocker(t, "port", broker, "5672/tcp")
	for {
		// A successful AMQP protocol negotiation confirms the listener behind Docker's host port.
		conn, err := net.DialTimeout("tcp", brokerAddr, 500*time.Millisecond)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte("AMQP\x00\x00\x09\x01"))
			var frame [1]byte
			_, err = io.ReadFull(conn, frame[:])
			_ = conn.Close()
			if err == nil && frame[0] == 1 {
				break
			}
		}
		if ready.Err() != nil {
			t.Fatal("fixture RabbitMQ failed to listen")
		}
		time.Sleep(300 * time.Millisecond)
	}
	for _, svc := range plan.Services {
		env := maps.Clone(svc.Environment)
		for dst, ref := range svc.SecretRefs {
			env[dst] = os.Getenv(ref)
		}
		env["MQ_DRIVER"] = "amqp"
		env["MQ_AMQP_HOST"] = "fixture-broker"
		env["MQ_AMQP_USERNAME"] = "fixture"
		env["MQ_AMQP_PASSWORD"] = brokerPass
		if svc.Alias == "user" {
			env["SERVER_EVENT_ENABLED"] = "true"
		}
		env["MONITOR_ENABLED"] = "false"
		env["INSTANCE_ID"] = "fixture-" + svc.Alias
		mounted := svc.Config
		if svc.Bootstrap != nil {
			mounted = svc.Bootstrap
		}
		args := []string{"--network", f.Network, "--network-alias", svc.Alias, "--env-file", fixtureEnvFile(t, env), "-v", linuxFixtureBinary(t, svc.Path, ".") + ":/service:ro", "-v", fixturePrivateFile(t, "config.yaml", mounted) + ":/cfg.yaml:ro"}
		for _, v := range svc.Volumes {
			args = append(args, "-v", v)
		}
		runFixtureContainer(t, append(args, fixtureImage, "/service", "-config=/cfg.yaml")...)
	}
	doc := map[string]any{"server": map[string]any{"listen": ":8080"}, "discovery": map[string]any{"type": "etcd", "etcd": map[string]any{"endpoints": eps, "prefix": "/examples/http", "username": "httpread", "password": os.Getenv(f.Roles["httpread"].PasswordEnv)}}, "routes": []any{map[string]any{"name": "order", "prefix": "/api/order", "strip_prefix": true, "service": "example-order", "middleware": map[string]any{"auth": map[string]any{"mode": "none"}}}}}
	data, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	g := runFixtureContainer(t, "--network", f.Network, "-p", "127.0.0.1::8080", "-v", linuxFixtureBinary(t, gateway, "./cmd/gateway")+":/gw:ro", "-v", fixturePrivateFile(t, "gateway.yaml", data)+":/cfg.yaml:ro", "-v", f.CAPath+":/ca.crt:ro", "-e", "SSL_CERT_FILE=/ca.crt", fixtureImage, "/gw", "-config=/cfg.yaml")
	addr := fixtureDocker(t, "port", g, "8080/tcp")
	call := func() (int, bool) {
		client := http.Client{Timeout: 2 * time.Second}
		res, err := client.Get("http://" + addr + "/api/order/hello?name=Goairix")
		if err != nil {
			return -1, false
		}
		defer func() { _ = res.Body.Close() }()
		var reply struct {
			Code    int
			Message string
			Data    struct {
				ServedBy string `json:"served_by"`
			}
		}
		if err := json.NewDecoder(res.Body).Decode(&reply); err != nil || res.StatusCode != 200 || reply.Code == 0 && !strings.Contains(reply.Message, "hello.max_name_runes") {
			return -1, false
		}
		return reply.Code, reply.Data.ServedBy == "fixture-user"
	}
	wait := func(ok func() bool) {
		t.Helper()
		until := time.Now().Add(40 * time.Second)
		for time.Now().Before(until) {
			if ok() {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatal("timed out waiting for gateway and direct gRPC response")
	}
	wait(func() bool { code, user := call(); return code == 200 && user })
	// Fail each candidate before startup and prove the admitted services still handle traffic.
	b := m.Backends["shared"]
	manifestData, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), manifestData, 0600); err != nil {
		t.Fatal(err)
	}
	full, err := f.Admin.Get(t.Context(), "/config/order")
	if err != nil || len(full.Kvs) != 1 {
		t.Fatal("expected seeded configuration")
	}
	withLimit := func(n int) []byte {
		var doc map[string]any
		if err := yaml.Unmarshal(full.Kvs[0].Value, &doc); err != nil {
			t.Fatal(err)
		}
		doc["hello"].(map[string]any)["max_name_runes"] = n
		data, err := yaml.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	docfile := fixturePrivateFile(t, "update.yaml", withLimit(3))
	if err := stack.PublishStackConfig(t.Context(), root, "order", docfile, plan, rt, locale.English, func(summary string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { code, _ := call(); return code == 0 })
	if _, err := f.Admin.Put(t.Context(), "/config/order", string(withLimit(64))); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { code, user := call(); return code == 200 && user })
	for _, tc := range []struct {
		name string
		auth stack.Auth
		noCA bool
	}{{"untrusted", f.Roles["httpwrite"], true}, {"read-only", f.Roles["httpread"], false}, {"single-key", f.Roles["single"], false}} {
		t.Run(tc.name, func(t *testing.T) {
			binding := stack.EndpointBinding{Root: root, BackendName: "shared", Backend: b, Key: "/examples/http/", Auth: tc.auth, Purpose: "candidate http register", Prefix: true, CheckWrite: true, Runtime: rt}
			if tc.noCA {
				binding.Backend.TLS = stack.TLS{}
			}
			_, err := stack.VerifyEndpoints(t.Context(), binding)
			if err == nil || !strings.Contains(err.Error(), binding.Purpose) {
				t.Fatalf("failed admission diagnostic: %v", err)
			}
			if code, user := call(); code != 200 || !user {
				t.Fatal("healthy control failed after rejected candidate")
			}
		})
	}
}
