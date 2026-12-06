package integration

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise the published command on a dirty repository, including a failed Wire run.
func TestAddOnEditedProject(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "goairix")
	command := func(ok bool, cwd, name string, args ...string) string {
		t.Helper()
		c := exec.CommandContext(t.Context(), name, args...)
		c.Dir = cwd
		c.Env = append(os.Environ(), "GOWORK=off")
		b, err := c.CombinedOutput()
		if (err == nil) != ok {
			t.Fatalf("%s %v: %v\n%s", name, args, err, b)
		}
		return string(b)
	}
	command(true, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	command(true, dir, bin, "new", "edited", "--go-module", "corp.example/edited/v2", "--components", "http")
	root := filepath.Join(dir, "edited")
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := port.Addr().String()
	n := port.Addr().(*net.TCPAddr).Port
	if err := port.Close(); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "configs/config.yaml")
	replaceFile(t, config, "port: 8080", "port: "+strconv.Itoa(n))
	if err := os.Chmod(config, 0600); err != nil {
		t.Fatal(err)
	}
	const localREADME = "# Billing service\n\nRun the billing smoke test before deploy.\n"
	readme := filepath.Join(root, "README.md")
	putBytes(t, readme, []byte(localREADME))
	route := filepath.Join(root, "internal/interfaces/http/router/router.go")
	replaceFile(t, route, `engine.GET("/hello", registry.HelloHandler.SayHello)`, `engine.GET("/invoice", func(c *gin.Context){c.String(200, localRoute())})
	engine.GET("/hello", registry.HelloHandler.SayHello)`)
	command(true, root, "git", "add", "internal/interfaces/http/router/router.go")
	putBytes(t, filepath.Join(filepath.Dir(route), "local.go"), []byte("package router\nimport \"golang.org/x/text/language\"\nfunc localRoute()string{return language.English.String()}\n"))
	command(true, root, "go", "mod", "edit", "-require=golang.org/x/text@v0.44.0")
	putBytes(t, filepath.Join(root, ".env"), []byte("SECRET=deployed\n"))
	// A project-owned script at the former tool path must stay untouched during add.
	localTool := "scripts/tools/generate.sh"
	if err := os.Mkdir(filepath.Join(root, "scripts/tools"), 0755); err != nil {
		t.Fatal(err)
	}
	putBytes(t, filepath.Join(root, localTool), []byte("#!/bin/sh\nexit 42\n"))
	original := readRecord(t, root)
	before := projectSnapshot(t, root)
	out := command(true, root, bin, "add", "redis", "--dry-run")
	if !strings.Contains(out, "redis") || strings.Contains(out, "deployed") {
		t.Fatalf("incorrect preview: %s", out)
	}
	if !strings.Contains(out, "README.md") {
		t.Fatal("preview omitted manual README update")
	}
	assertSameProject(t, before, projectSnapshot(t, root))

	wire := filepath.Join(root, "internal/di/wire.go")
	old := fileBytes(t, wire)
	putBytes(t, wire, bytes.ReplaceAll(old, []byte("InfrastructureSet,"), []byte("InfrastructureSet, missingBinding,")))
	if bytes.Equal(old, fileBytes(t, wire)) {
		t.Fatal("Wire fixture did not change")
	}
	failed := projectSnapshot(t, root)
	command(false, root, bin, "add", "redis")
	assertSameProject(t, failed, projectSnapshot(t, root))
	putBytes(t, wire, old)
	command(true, root, bin, "add", "redis")
	after := projectSnapshot(t, root)
	for _, f := range []string{"internal/interfaces/http/router/router.go", "internal/interfaces/http/router/local.go", ".git/index", ".env", localTool} {
		if before[f] != after[f] {
			t.Errorf("%s changed", f)
		}
	}
	if after["configs/config.yaml"].mode.Perm() != 0600 || !strings.Contains(string(fileBytes(t, filepath.Join(root, "go.mod"))), "golang.org/x/text v0.44.0") {
		t.Fatal("configuration mode or module upgrade lost")
	}
	if got := string(fileBytes(t, readme)); got != localREADME {
		t.Fatalf("project README changed: %q", got)
	}
	updated := readRecord(t, root)
	if original.Template != updated.Template || original.CLIVersion != updated.CLIVersion || !slices.Equal(updated.Components, []string{"http", "redis"}) {
		t.Fatalf("record %+v", updated)
	}
	command(true, root, bin, "add", "redis")
	assertSameProject(t, after, projectSnapshot(t, root))
	binary := filepath.Join(dir, "service")
	command(true, root, "go", "build", "-o", binary, ".")
	start := func(t *testing.T, env ...string) {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		cmd := exec.CommandContext(ctx, binary)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), env...)
		if err := cmd.Start(); err != nil {
			stop()
			t.Fatal(err)
		}
		t.Cleanup(func() { stop(); _ = cmd.Wait() })
	}
	start(t)
	fetchAddedRoute(t, "http://"+addr+"/invoice", "en")
	t.Run("explicit-redis", func(t *testing.T) {
		if err := exec.CommandContext(t.Context(), "docker", "info", "--format", "{{.ServerVersion}}").Run(); err != nil {
			t.Skip("Docker is required for the live Redis fixture")
		}
		id := strings.TrimSpace(runAt(t, root, "docker", "run", "--rm", "-d", "-p", "127.0.0.1::6379", "redis:7-alpine"))
		t.Cleanup(func() { runAtCleanup(t, "docker", "rm", "-f", id) })
		hostport := strings.TrimSpace(runAt(t, root, "docker", "port", id, "6379/tcp"))
		host, redisPort, err := net.SplitHostPort(hostport)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(15 * time.Second); ; {
			probe := exec.CommandContext(t.Context(), "docker", "exec", id, "redis-cli", "ping")
			out, err := probe.Output()
			if err == nil && strings.TrimSpace(string(out)) == "PONG" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("Redis did not become ready: %s, %v", out, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		endpoint := "http://" + l.Addr().String() + "/hello?name=Goairix"
		servicePort := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		start(t, "SERVER_HTTP_PORT="+strconv.Itoa(servicePort), "REDIS_ENABLED=true", "CACHE_REDIS_HOST="+host, "CACHE_REDIS_PORT="+redisPort, "CACHE_REDIS_DB=1")
		fetchAddedRoute(t, endpoint, "Hello, Goairix!")
		key := "edited:ns:hello|fmt:json|k:greeting"
		if pat := runAt(t, root, "docker", "exec", id, "redis-cli", "-n", "1", "get", key); !strings.Contains(pat, "{name}") {
			t.Fatalf("missing cached greeting %q", pat)
		}
		runAt(t, root, "docker", "exec", id, "redis-cli", "-n", "1", "set", key, `"Cached, {name}!"`)
		fetchAddedRoute(t, endpoint, "Cached, Goairix!")
	})
}

func fetchAddedRoute(t *testing.T, url, want string) {
	t.Helper()
	client := http.Client{Timeout: time.Second}
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
		resp, err := client.Get(url)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Fatalf("%s: %s, %v", url, b, err)
		}
		return
	}
	t.Fatalf("service did not start at %s", url)
}

func TestAddWithoutHello(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "goairix")
	run := func(where, tool string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = where
		cmd.Env = append(os.Environ(), "GOWORK=off")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", tool, args, err, b)
		}
		return string(b)
	}
	run("../..", "go", "build", "-o", bin, "./cmd/goairix")
	run(dir, bin, "new", "custom", "--go-module", "corp.example/custom", "--components", "http")
	root := filepath.Join(dir, "custom")
	for _, d := range []string{"internal/application/hello", "internal/domain/hello", "internal/interfaces/http", "internal/di", "internal/infrastructure/persistence/repository/hello", "internal/infrastructure/server/http", "cmd/app"} {
		if err := os.RemoveAll(filepath.Join(root, d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "internal/di"), 0755); err != nil {
		t.Fatal(err)
	}
	putBytes(t, filepath.Join(root, "main.go"), []byte("package main\nimport (\"context\";\"corp.example/custom/internal/di\")\nfunc main(){_ = di.Run(context.Background(),\"\")}\n"))
	custom := []byte("package di\nimport \"context\"\nfunc Run(context.Context, string) error { return nil }\n")
	putBytes(t, filepath.Join(root, "internal/di/app.go"), custom)
	before := projectSnapshot(t, root)
	out := run(root, bin, "add", "redis", "database", "--dry-run")
	if !strings.Contains(out, "Manual") || !strings.Contains(out, "internal/di") {
		t.Fatalf("missing binding guidance: %s", out)
	}
	assertSameProject(t, before, projectSnapshot(t, root))
	run(root, bin, "add", "redis", "database")
	if !bytes.Equal(custom, fileBytes(t, filepath.Join(root, "internal/di/app.go"))) {
		t.Fatal("custom application changed")
	}
	tree := projectSnapshot(t, root)
	for _, client := range []string{"internal/infrastructure/pkg/redis/redis.go", "internal/infrastructure/pkg/db/db.go"} {
		if _, ok := tree[client]; !ok {
			t.Fatalf("missing generic client %s", client)
		}
	}
	for p := range tree {
		if strings.Contains(p, "/hello/") || strings.HasSuffix(p, "/hello.go") || strings.HasSuffix(p, "/hello_test.go") {
			t.Fatalf("recreated Hello at %s", p)
		}
	}
}

func TestAddCompositions(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "goairix")
	runAt(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	for _, tc := range []struct {
		name, base   string
		add          []string
		file, marker string
	}{
		{"gateway", "http", []string{"gateway"}, "cmd/app/app.go", "pubs.PublishHTTP"},
		{"mq-monitor", "mq", []string{"observability"}, "internal/infrastructure/pkg/mq/mq.go", "instrumentation.Subscriber"},
		{"rpc-discovery", "http", []string{"grpc-client", "registry"}, "internal/di/provider/grpc_clients.go", "NewGRPCClients"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runAt(t, root, bin, "new", tc.name, "--go-module", "corp.example/"+tc.name, "--components", tc.base)
			project := filepath.Join(root, tc.name)
			runAt(t, project, bin, append([]string{"add"}, tc.add...)...)
			if got := fileBytes(t, filepath.Join(project, tc.file)); !bytes.Contains(got, []byte(tc.marker)) {
				t.Fatalf("%s missing from %s", tc.marker, tc.file)
			}
			switch tc.name {
			case "gateway":
				if bytes.Count(fileBytes(t, filepath.Join(project, "internal/di/wire_gen.go")), []byte("provideHTTPServer(")) != 1 {
					t.Fatal("HTTP listener is not shared")
				}
			case "rpc-discovery":
				if _, err := os.Stat(filepath.Join(project, "internal/infrastructure/server/grpc/server.go")); !os.IsNotExist(err) {
					t.Fatalf("unexpected gRPC server, %v", err)
				}
			}
		})
	}
}

func TestAddStorageToHTTP(t *testing.T) {
	parent := t.TempDir()
	bin := filepath.Join(parent, "goairix")
	runAt(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	runAt(t, parent, bin, "new", "web", "--go-module", "example.org/web", "--components", "http")
	root := filepath.Join(parent, "web")
	uploads := filepath.Join(root, "uploads")
	if err := os.Mkdir(uploads, 0755); err != nil {
		t.Fatal(err)
	}
	asset := filepath.Join(uploads, "photo")
	putBytes(t, asset, []byte("user content"))
	before := trackedAndUntracked(t, root)
	preview := runAt(t, root, bin, "add", "storage", "--dry-run")
	if !slices.Contains(strings.Fields(preview), "uploads/.gitignore") {
		t.Fatal("storage placeholder missing from preview")
	}
	assertSameProject(t, before, trackedAndUntracked(t, root))
	runAt(t, root, bin, "add", "storage")
	if !readRecord(t, root).Has("storage") || string(fileBytes(t, asset)) != "user content" {
		t.Fatal("storage installation did not preserve the uploaded file")
	}
	if got := fileBytes(t, filepath.Join(uploads, ".gitignore")); !bytes.Equal(got, fileBytes(t, "../../internal/scaffold/templates/components/storage/uploads/.gitignore")) {
		t.Fatal("installed upload ignore rules differ from the template")
	}
	runAt(t, root, "git", "check-ignore", "uploads/photo")
}
