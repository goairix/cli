// These fixtures build two real CLI binaries from the current implementation.
// Only the release host of the test builds points to the local asset server.
package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goairix/cli/internal/scaffold"
	"gopkg.in/yaml.v3"
)

type compatFixture struct {
	a, b, root, home, cache, oldProject, port string
	env                                       []string
	asset                                     []byte
	lock                                      scaffold.TemplateLock
	mu                                        sync.Mutex
	status                                    int
	requests                                  []string
	payload                                   []byte
	truncate                                  bool
}

func fileBytes(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func putBytes(t *testing.T, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(name, b, 0644); err != nil {
		t.Fatal(err)
	}
}
func replaceFile(t *testing.T, name, old, new string) {
	t.Helper()
	b := fileBytes(t, name)
	if bytes.Count(b, []byte(old)) != 1 {
		t.Fatalf("fixture needs one %q in %s", old, name)
	}
	putBytes(t, name, bytes.Replace(b, []byte(old), []byte(new), 1))
}
func (f *compatFixture) exec(t *testing.T, ok bool, dir, bin string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Dir = dir
	cmd.Env = f.env
	out, err := cmd.CombinedOutput()
	if (err == nil) != ok {
		t.Fatalf("%s %v in %s: %v\n%s", filepath.Base(bin), args, dir, err, out)
	}
	return string(out)
}

func makeCompatFixture(t *testing.T) *compatFixture {
	t.Helper()
	f := &compatFixture{root: t.TempDir(), home: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.URL.Path)
		if f.truncate {
			w.Header().Set("Content-Length", strconv.Itoa(len(f.payload)+64))
		}
		w.WriteHeader(f.status)
		_, _ = w.Write(f.payload)
	}))
	t.Cleanup(srv.Close)
	f.status = http.StatusOK
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	tool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	goenv := exec.Command(tool, "env", "-json", "GOMODCACHE", "GOCACHE", "GOPATH")
	goenv.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	b, err := goenv.Output()
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]string
	if err = json.Unmarshal(b, &vars); err != nil {
		t.Fatal(err)
	}
	vars["GOWORK"] = "off"
	vars["GOTOOLCHAIN"] = "local"
	vars["PATH"] = filepath.Dir(tool) + string(os.PathListSeparator) + os.Getenv("PATH")
	vars["HOME"] = f.home
	vars["XDG_CACHE_HOME"] = filepath.Join(f.home, "cache")
	vars["GIT_CONFIG_NOSYSTEM"] = "1"
	vars["GIT_CONFIG_GLOBAL"] = os.DevNull
	if os.Getenv("GOAIRIX_TOOL_CACHE") == "" {
		vars["GOAIRIX_TOOL_CACHE"] = filepath.Join(f.home, "tools")
	}
	f.env = os.Environ()
	for k, v := range vars {
		f.env = append(f.env, k+"="+v)
	}
	f.cache = filepath.Join(vars["XDG_CACHE_HOME"], "goairix", "templates")
	if runtime.GOOS == "darwin" {
		f.cache = filepath.Join(f.home, "Library", "Caches", "goairix", "templates")
	}
	src := filepath.Join(f.root, "src")
	for _, sub := range []string{"internal", "cmd", "skills"} {
		if err := os.CopyFS(filepath.Join(src, sub), os.DirFS(filepath.Join(repo, sub))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		putBytes(t, filepath.Join(src, name), fileBytes(t, filepath.Join(repo, name)))
	}
	base := filepath.Join(src, "internal", "scaffold")
	replaceFile(t, filepath.Join(base, "resolve_pack.go"), "https://github.com/goairix/cli/releases/download/", srv.URL+"/goairix/cli/releases/download/")
	f.a = filepath.Join(f.root, "cli-A")
	f.b = filepath.Join(f.root, "cli-B")
	// Build A with the exact historical asset. B has the current layout, catalog and engine.
	templates := filepath.Join(base, "templates")
	current := filepath.Join(f.root, "current-templates")
	if err := os.Rename(templates, current); err != nil {
		t.Fatal(err)
	}
	f.asset = fileBytes(t, filepath.Join(repo, "tests/integration/testdata/templates-v0.1.0.zip"))
	const historicalDigest = "813ab094e62b4fc51fbb52c898e26e5a2c02909749f882af8d074d5608498d99"
	if fmt.Sprintf("%x", sha256.Sum256(f.asset)) != historicalDigest {
		t.Fatal("historical release asset changed")
	}
	archive, err := zip.NewReader(bytes.NewReader(f.asset), int64(len(f.asset)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(templates, archive); err != nil {
		t.Fatal(err)
	}
	f.payload = f.asset
	var old scaffold.Manifest
	if err := json.Unmarshal(fileBytes(t, filepath.Join(templates, "manifest.json")), &old); err != nil {
		t.Fatal(err)
	}
	f.lock = scaffold.TemplateLock{Version: old.Version, AppCommit: old.AppCommit, SHA256: historicalDigest}
	versionFile := filepath.Join(base, "project.go")
	versionLine := func(v string) string { return fmt.Sprintf("const Version = %q", v) }
	replaceFile(t, versionFile, versionLine(scaffold.Version), versionLine(old.Version))
	f.exec(t, true, src, tool, "build", "-o", f.a, "./cmd/goairix")
	if err := os.RemoveAll(templates); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(current, templates); err != nil {
		t.Fatal(err)
	}
	replaceFile(t, versionFile, versionLine(old.Version), versionLine(scaffold.Version))
	f.exec(t, true, src, tool, "build", "-o", f.b, "./cmd/goairix")
	newZip := filepath.Join(f.root, "b.zip")
	f.exec(t, true, src, tool, "run", "./cmd/templatepack", "-tag", scaffold.Version, "-o", newZip)
	if bytes.Equal(fileBytes(t, newZip), f.asset) {
		t.Fatal("the fixture releases must differ")
	}
	f.oldProject = filepath.Join(f.root, "old-api")
	f.exec(t, true, f.root, f.a, "new", "old-api", "--go-module", "example.org/compat/old-api/v2", "--components", "http")
	if got := readRecord(t, f.oldProject); got.Template != f.lock || got.CLIVersion != f.lock.Version {
		t.Fatalf("new did not record its release asset: %+v", got)
	}
	f.expectRequests(t, 0, f.lock)
	f.exec(t, true, f.oldProject, "git", "add", "-A")
	f.exec(t, true, f.oldProject, "git", "-c", "user.email=compat@example.org", "-c", "user.name=Compat", "-c", "core.hooksPath="+os.DevNull, "commit", "--allow-empty", "-m", "test: baseline")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.port = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(f.oldProject, "configs", "config.yaml")
	replaceFile(t, settings, "port: 8080", "port: "+f.port)
	router := filepath.Join(f.oldProject, "internal", "interfaces", "http", "router.go")
	replaceFile(t, router, "return r", "r.GET(\"/local-route\",func(c *gin.Context){c.String(200,\"owned by the project\")}); return r")
	f.exec(t, true, f.oldProject, "git", "add", "internal/interfaces/http/router.go")
	putBytes(t, filepath.Join(f.oldProject, "local-notes.txt"), []byte("not tracked\n"))
	return f
}

func readRecord(t *testing.T, dir string) scaffold.Project {
	t.Helper()
	var p scaffold.Project
	if err := yaml.Unmarshal(fileBytes(t, filepath.Join(dir, ".goairix.yaml")), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *compatFixture) copyProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(f.oldProject)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (f *compatFixture) expectRequests(t *testing.T, n int, lock scaffold.TemplateLock) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	p := "/goairix/cli/releases/download/" + lock.Version + "/goairix-templates.zip"
	if len(f.requests) != n || slices.ContainsFunc(f.requests, func(s string) bool { return s != p }) {
		t.Fatalf("expected %d requests for %s, got %v", n, p, f.requests)
	}
	f.requests = nil
}

type compatEntry struct {
	mode fs.FileMode
	sum  [sha256.Size]byte
}

func projectSnapshot(t *testing.T, dir string) map[string]compatEntry {
	t.Helper()
	files := map[string]compatEntry{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := compatEntry{mode: info.Mode()}
		if !d.IsDir() {
			entry.sum = sha256.Sum256(fileBytes(t, filepath.Join(dir, p)))
		}
		files[p] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertSameProject(t *testing.T, want, got map[string]compatEntry) {
	t.Helper()
	if !maps.Equal(want, got) {
		for p, old := range want {
			if current, ok := got[p]; !ok || old != current {
				t.Errorf("changed or missing %s", p)
			}
		}
		for p := range got {
			if _, ok := want[p]; !ok {
				t.Errorf("unexpected file %s", p)
			}
		}
		t.FailNow()
	}
}

func TestNewCLIAddsToOldProject(t *testing.T) {
	f := makeCompatFixture(t)
	reference := f.copyProject(t)
	f.exec(t, true, reference, f.a, "add", "redis")
	f.expectRequests(t, 0, f.lock)
	want := projectSnapshot(t, reference)

	preview := f.copyProject(t)
	before := projectSnapshot(t, preview)
	out := f.exec(t, true, preview, f.b, "add", "redis", "--dry-run")
	if !strings.Contains(out, "redis") {
		t.Fatalf("missing Redis preview: %s", out)
	}
	f.expectRequests(t, 1, f.lock)
	assertSameProject(t, before, projectSnapshot(t, preview))
	cached := filepath.Join(f.cache, f.lock.SHA256+".zip")
	if !bytes.Equal(fileBytes(t, cached), f.asset) {
		t.Fatal("cold preview cached the wrong asset")
	}
	if err := os.Remove(cached); err != nil {
		t.Fatal(err)
	}

	// The historical WebSocket block includes a JWT explanation beside the new keys.
	t.Run("documented WebSocket settings", func(t *testing.T) {
		project := f.copyProject(t)
		envFile := filepath.Join(project, ".env.example")
		replaceFile(t, envFile, "# SERVER_HTTP_PORT=8080", "# SERVER_HTTP_PORT=8181")
		f.exec(t, true, project, f.b, "add", "websocket")
		env := string(fileBytes(t, envFile))
		for _, want := range []string{"# SERVER_HTTP_PORT=8181", "# HS256 user access tokens", "# SECURITY_JWT_ISSUER="} {
			if !strings.Contains(env, want) {
				t.Fatalf("missing %q in merged settings", want)
			}
		}
		f.expectRequests(t, 1, f.lock)
		if err := os.Remove(cached); err != nil {
			t.Fatal(err)
		}
	})

	cold := f.copyProject(t)
	f.exec(t, true, cold, f.b, "add", "redis")
	f.expectRequests(t, 1, f.lock)
	assertSameProject(t, want, projectSnapshot(t, cold))
	record := readRecord(t, cold)
	if record.CLIVersion != f.lock.Version || record.Template != f.lock || !slices.Equal(record.Components, []string{"http", "redis"}) {
		t.Fatalf("wrong record after add: %+v", record)
	}
	f.mu.Lock()
	f.status = http.StatusServiceUnavailable
	f.mu.Unlock()
	hot := f.copyProject(t)
	f.exec(t, true, hot, f.b, "add", "redis")
	f.exec(t, true, hot, f.b, "add", "redis")
	f.expectRequests(t, 0, f.lock)
	assertSameProject(t, want, projectSnapshot(t, hot))
	f.exec(t, true, hot, "go", "test", "./...")
	service := filepath.Join(f.root, "service")
	f.exec(t, true, hot, "go", "build", "-o", service, ".")
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, service)
	cmd.Dir = hot
	cmd.Env = f.env
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { cancel(); <-done }()
	client := http.Client{Timeout: time.Second}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:" + f.port + "/local-route")
		if err == nil {
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != 200 || string(body) != "owned by the project" {
				t.Fatalf("local route: HTTP %d, %q, %v", resp.StatusCode, body, err)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	err := <-done
	done <- err
	t.Fatalf("old route did not start: %v\n%s", err, log.String())
}

func wrongPackFormat(t *testing.T, asset []byte) []byte {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(asset), int64(len(asset)))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, file := range r.File {
		src, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(src)
		_ = src.Close()
		if err != nil {
			t.Fatal(err)
		}
		if file.Name == "manifest.json" {
			var m scaffold.Manifest
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			m.Format = 96
			data, err = json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
		}
		h := file.FileHeader
		dst, err := w.CreateHeader(&h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestLockedPackFailurePreservesProject(t *testing.T) {
	f := makeCompatFixture(t)
	for _, tc := range []struct{ name, expects string }{
		{"unreachable", "HTTP 503"}, {"missing asset", "HTTP 404"}, {"interrupted", "EOF"}, {"wrong digest", "SHA-256"}, {"corrupt cache", "remove invalid template cache"}, {"wrong tag", "does not match lock"}, {"wrong commit", "does not match lock"}, {"unknown format", "unsupported template pack format"}, {"newer-only component", "v0.2.0"}, {"newer-only alias", "alias full is not available"},
	} {
		for _, dry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/preview=%v", tc.name, dry), func(t *testing.T) {
				if err := os.RemoveAll(f.cache); err != nil {
					t.Fatal(err)
				}
				dir := f.copyProject(t)
				record := readRecord(t, dir)
				payload := f.asset
				status := 200
				truncated := false
				component := "redis"
				requests := 1
				switch tc.name {
				case "unreachable":
					status = 503
				case "missing asset":
					status = 404
				case "interrupted":
					truncated = true
				case "wrong digest":
					payload = []byte("incorrect asset")
				case "corrupt cache":
					requests = 0
					if err := os.MkdirAll(f.cache, 0700); err != nil {
						t.Fatal(err)
					}
					putBytes(t, filepath.Join(f.cache, f.lock.SHA256+".zip"), []byte("corrupt"))
				case "wrong tag":
					record.Template.Version = "v62.0.2"
				case "wrong commit":
					record.Template.AppCommit = strings.Repeat("a", 40)
				case "unknown format":
					payload = wrongPackFormat(t, payload)
					record.Template.SHA256 = fmt.Sprintf("%x", sha256.Sum256(payload))
				case "newer-only component":
					component = "health"
				case "newer-only alias":
					component = "full"
				}
				b, err := yaml.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				putBytes(t, filepath.Join(dir, ".goairix.yaml"), b)
				f.mu.Lock()
				f.payload = payload
				f.status = status
				f.truncate = truncated
				f.mu.Unlock()
				before := projectSnapshot(t, dir)
				args := []string{"add", component}
				if dry {
					args = append(args, "--dry-run")
				}
				out := f.exec(t, false, dir, f.b, args...)
				if !strings.Contains(out, tc.expects) || !strings.Contains(out, record.Template.Version) {
					t.Fatalf("unexpected error: %s", out)
				}
				f.expectRequests(t, requests, record.Template)
				assertSameProject(t, before, projectSnapshot(t, dir))
				if tc.name != "corrupt cache" && tc.name != "newer-only component" && tc.name != "newer-only alias" {
					if entries, err := os.ReadDir(f.cache); err != nil && !os.IsNotExist(err) || len(entries) != 0 {
						t.Fatalf("failed download entered cache: %v, %v", entries, err)
					}
				}
			})
		}
	}
}

// The historical template keeps one package per business or protocol, including its Wire declarations.
func TestModuleOnLockedFlatProject(t *testing.T) {
	f := makeCompatFixture(t)
	root := f.oldProject
	record := readRecord(t, root)
	out := strings.Fields(f.exec(t, true, root, f.b, "module", "add", "user"))
	for _, path := range []string{"internal/domain/user/user.go", "internal/application/user/service.go", "internal/interfaces/http/user.go", "internal/di/user_module.go"} {
		if !slices.Contains(out, path) {
			t.Fatalf("missing historical layout path %s in %v", path, out)
		}
	}
	// Exercise the real Wire loader with the flat di package's provider.
	injector := filepath.Join(root, "internal/di/wire_user.go")
	putBytes(t, injector, []byte(`//go:build wireinject

package di
import (
	"github.com/google/wire"
	handler "`+record.Module+`/internal/interfaces/http"
)
func wireUser() *handler.UserHandler { panic(wire.Build(UserModuleSet)) }
`))
	wire := strings.TrimSpace(f.exec(t, true, root, "./scripts/tools/resolve.sh", "wire"))
	f.exec(t, true, root, wire, "./internal/di")
	f.exec(t, true, root, "go", "test", "-mod=readonly", "./...")
	if got := readRecord(t, root); got.Template != record.Template {
		t.Fatalf("module changed the project lock: %+v", got.Template)
	}

	// A flat protocol package can contain handwritten code even when that component is disabled.
	owned := filepath.Join(root, "internal/interfaces/grpc/stock.go")
	if err := os.MkdirAll(filepath.Dir(owned), 0755); err != nil {
		t.Fatal(err)
	}
	putBytes(t, owned, []byte("package grpc\n"))
	if got := f.exec(t, false, root, f.b, "module", "add", "stock", "--dry-run"); !strings.Contains(got, "internal/interfaces/grpc/stock.go") {
		t.Fatal(got)
	}
}

func TestFlatProviderCoexistence(t *testing.T) {
	f := makeCompatFixture(t)
	t.Run("component added after business module", func(t *testing.T) {
		root := f.copyProject(t)
		f.exec(t, true, root, f.b, "module", "add", "gateway")
		f.exec(t, true, root, f.b, "add", "gateway")
		if !readRecord(t, root).Has("gateway") {
			t.Fatal("gateway component missing from project record")
		}
	})
	t.Run("component added before business module", func(t *testing.T) {
		root := f.copyProject(t)
		f.exec(t, true, root, f.b, "add", "gateway")
		file := filepath.Join(root, "internal/di/gateway.go")
		before := fileBytes(t, file)
		f.exec(t, true, root, f.b, "module", "add", "gateway")
		if !bytes.Equal(before, fileBytes(t, file)) {
			t.Fatal("module replaced the gateway component")
		}
	})
	t.Run("wireinject declaration", func(t *testing.T) {
		root := f.copyProject(t)
		file := filepath.Join(root, "internal/di/payments_wire.go")
		putBytes(t, file, []byte(`//go:build wireinject

package di
import (
	"github.com/google/wire"
	"example.org/compat/old-api/v2/internal/application/hello"
)
var PaymentModuleSet = wire.NewSet(hello.New)
`))
		wire := strings.TrimSpace(f.exec(t, true, root, "./scripts/tools/resolve.sh", "wire"))
		f.exec(t, true, root, wire, "./internal/di")
		before := trackedAndUntracked(t, root)
		out := f.exec(t, false, root, f.b, "module", "add", "payment")
		if !strings.Contains(out, "PaymentModuleSet redeclared") {
			t.Fatal(out)
		}
		assertSameProject(t, before, trackedAndUntracked(t, root))
	})
}
