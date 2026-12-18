package stack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/sumdb/dirhash"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestStackGoMinimumMatchesGeneratedModule(t *testing.T) {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := scaffold.NewProject(pack, "sample", "example.com/sample", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	m, err := modfile.Parse("go.mod", files["go.mod"].Data, nil)
	if err != nil || m.Go == nil || "go"+m.Go.Version != minimumGo {
		t.Fatalf("stack SDK %s disagrees with generated go.mod: %s (%v)", minimumGo, files["go.mod"].Data, err)
	}
}

// The discovery fixture runs as a native executable on each supported host.
func TestMain(m *testing.M) {
	if os.Getenv("GOAIRIX_TEST_GO_ENV") == "1" {
		if os.Getenv("GOTOOLCHAIN") != "local" || os.Getenv("GOWORK") != "off" {
			os.Exit(1)
		}
		data, err := os.ReadFile(os.Args[0] + ".json")
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(data)
		return
	}
	os.Exit(m.Run())
}

func TestLocalGoSelectionIsOfflineAndRespectsMinimum(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOAIRIX_TEST_GO_ENV", "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Windows holds the running test image open, including any hard links to it.
	image, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	binary := "go"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	t.Setenv("GOROOT", "")
	t.Setenv("GOMODCACHE", "")
	t.Setenv("GOTOOLCHAIN", "go1.25.6")
	fake := func(root, version string) string {
		t.Helper()
		file := filepath.Join(root, "bin", binary)
		env, err := json.Marshal(map[string]string{"GOVERSION": version, "GOROOT": root})
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, file+".json", string(env))
		if err := os.WriteFile(file, image, 0700); err != nil {
			t.Fatal(err)
		}
		return filepath.Dir(file)
	}
	old := fake(filepath.Join(home, "old"), "go1.26.9")
	exact := fake(filepath.Join(home, "sdk", minimumGo), minimumGo)
	newer := fake(filepath.Join(home, "go", "go1.27.4"), "go1.27.4")
	inside := fake(filepath.Join(root, "untrusted"), "go1.99.1")
	t.Setenv("PATH", strings.Join([]string{old, inside, exact}, string(os.PathListSeparator)))
	got := localGo(t.Context(), root)
	if len(got) != 2 || !slices.Contains(got, LocalSDK{"go1.27.4", filepath.Dir(newer)}) ||
		!slices.Contains(got, LocalSDK{minimumGo, filepath.Dir(exact)}) {
		t.Fatalf("discovered %+v", got)
	}
	sdk, err := stackGo(t.Context(), root, func([]LocalSDK) (string, error) { return filepath.Dir(newer), nil })
	if err != nil || sdk != filepath.Dir(newer) || os.Getenv("GOTOOLCHAIN") != "go1.25.6" {
		t.Fatalf("selection = %s, %v", sdk, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local selection touched .go: %v", err)
	}
}

func TestStackSDKDownloadAndOfflineReuse(t *testing.T) {
	for _, ext := range []string{".tar.gz", ".zip"} {
		t.Run(ext, func(t *testing.T) { testStackSDKDownloadAndOfflineReuse(t, ext) })
	}
}

func testStackSDKDownloadAndOfflineReuse(t *testing.T, ext string) {
	cache := t.TempDir()
	data := "fixture go"
	var buf bytes.Buffer
	if ext == ".zip" {
		w := zip.NewWriter(&buf)
		f, err := w.Create("go/bin/go")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&buf)
		w := tar.NewWriter(gz)
		if err := w.WriteHeader(&tar.Header{Name: "go/bin/go", Mode: 0755, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(w.Close(), gz.Close()); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := dirhash.Hash1([]string{"go/bin/go"}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data)), nil })
	if err != nil {
		t.Fatal(err)
	}
	release := goRelease{fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), tree}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buf.Bytes()) }))
	defer srv.Close()
	url := srv.URL + "/test" + ext
	bad := goRelease{"invalid", tree}
	if _, err := bad.install(t.Context(), cache, "test", url); err == nil {
		t.Fatal("accepted corrupt download")
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial installation: %v, %v", entries, err)
	}
	sdk, err := release.install(t.Context(), cache, "test", url)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if reused, err := release.install(t.Context(), cache, "test", url); err != nil || reused != sdk {
		t.Fatalf("offline reuse: %s, %v", reused, err)
	}
	writeTestFile(t, filepath.Join(sdk, "bin", "go"), "changed")
	if _, err := release.install(t.Context(), cache, "test", url); err == nil {
		t.Fatal("accepted altered cached SDK")
	}
}

func TestStackGoRejectsLinkedCache(t *testing.T) {
	root, external := t.TempDir(), t.TempDir()
	if err := os.Symlink(external, filepath.Join(root, ".go")); err != nil {
		t.Fatal(err)
	}
	if _, err := stackGo(t.Context(), root, nil); err == nil {
		t.Fatal("accepted symlink for .go")
	}
	entries, err := os.ReadDir(external)
	if err != nil || len(entries) != 0 {
		t.Fatalf("external directory touched: %v %v", entries, err)
	}
}

func TestStackSDKDownloadUsesContextProxy(t *testing.T) {
	cache := t.TempDir()
	data := "proxied go"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: "go/bin/go", Mode: 0755, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, data); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	tree, err := dirhash.Hash1([]string{"go/bin/go"}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data)), nil })
	if err != nil {
		t.Fatal(err)
	}
	release := goRelease{fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), tree}

	var seenHost string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		_, _ = w.Write(buf.Bytes())
	}))
	defer proxySrv.Close()

	ctx := scaffold.ContextWithProxy(t.Context(), proxySrv.URL)
	if _, err := release.install(ctx, cache, "proxied", "http://example.invalid/go.tar.gz"); err != nil {
		t.Fatalf("proxied install failed: %v", err)
	}
	if seenHost != "example.invalid" {
		t.Fatalf("proxy saw host %q, want example.invalid", seenHost)
	}
}

func TestResolveProxyContextPromptsOnce(t *testing.T) {
	calls := 0
	var gotProbe string
	ask := func(probeURL string) (string, error) {
		calls++
		gotProbe = probeURL
		return "http://127.0.0.1:7890", nil
	}
	ctx, err := resolveProxyContext(t.Context(), ask, "https://dl.google.com/go/")
	if err != nil {
		t.Fatal(err)
	}
	ctx, err = resolveProxyContext(ctx, ask, "https://proxy.golang.org")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotProbe != "https://dl.google.com/go/" || scaffold.ProxyFromContext(ctx) != "http://127.0.0.1:7890" {
		t.Fatalf("calls=%d probe=%q proxy=%q", calls, gotProbe, scaffold.ProxyFromContext(ctx))
	}

	// When direct ("") was chosen for one host, a different host can still resolve a proxy if needed.
	var probes []string
	askMixed := func(probeURL string) (string, error) {
		probes = append(probes, probeURL)
		if strings.Contains(probeURL, "github.com") {
			return "http://127.0.0.1:7897", nil
		}
		return "", nil
	}
	mctx, err := resolveProxyContext(t.Context(), askMixed, "http://git.internal")
	if err != nil || scaffold.ProxyFromContext(mctx) != "" {
		t.Fatalf("internal host: proxy=%q err=%v", scaffold.ProxyFromContext(mctx), err)
	}
	mctx, err = resolveProxyContext(mctx, askMixed, "https://github.com")
	if err != nil || scaffold.ProxyFromContext(mctx) != "http://127.0.0.1:7897" {
		t.Fatalf("github host: proxy=%q err=%v", scaffold.ProxyFromContext(mctx), err)
	}
	mctx, err = resolveProxyContext(mctx, askMixed, "https://dl.google.com/go/")
	if err != nil || len(probes) != 2 || scaffold.ProxyFromContext(mctx) != "http://127.0.0.1:7897" {
		t.Fatalf("cached proxy re-probed: probes=%v proxy=%q err=%v", probes, scaffold.ProxyFromContext(mctx), err)
	}
}

func TestIsRemoteRepo(t *testing.T) {
	for _, tc := range []struct {
		repo string
		want bool
	}{
		{"", false},
		{"/tmp/local/repo", false},
		{"file:///tmp/local/repo", false},
		{"https://github.com/goairix/gateway.git", true},
		{"http://git.example.com/team/svc.git", true},
		{"ssh://git@example.com/team/svc.git", true},
		{"git@github.com:goairix/gateway.git", true},
	} {
		if got := isRemoteRepo(tc.repo); got != tc.want {
			t.Fatalf("isRemoteRepo(%q) = %v, want %v", tc.repo, got, tc.want)
		}
	}
}

func TestStackSDKInstallFallsBackToMirrorAndReportsProgress(t *testing.T) {
	cache := t.TempDir()
	data := "mirror go"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: "go/bin/go", Mode: 0755, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, data); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	tree, err := dirhash.Hash1([]string{"go/bin/go"}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data)), nil })
	if err != nil {
		t.Fatal(err)
	}
	release := goRelease{fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), tree}

	primaryFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer primaryFail.Close()

	mirrorOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buf.Bytes())
	}))
	defer mirrorOK.Close()

	var progress bytes.Buffer
	ctx := WithProgressOutput(t.Context(), &progress, locale.Chinese, false)
	sdk, err := release.installFromURLs(ctx, cache, "mirrored", []string{
		primaryFail.URL + "/go.tar.gz",
		mirrorOK.URL + "/go.tar.gz",
	})
	if err != nil || sdk == "" {
		t.Fatalf("mirror fallback failed: sdk=%q err=%v\nout=%s", sdk, err, progress.String())
	}
	for _, want := range []string{"切换备用源", "正在校验并解压 mirrored"} {
		if !strings.Contains(progress.String(), want) {
			t.Errorf("progress output missing %q:\n%s", want, progress.String())
		}
	}
}

func TestOrderURLsByDirectSpeedPicksFastest(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(600 * time.Millisecond):
			_, _ = w.Write([]byte("slow"))
		}
	}))
	defer slow.Close()

	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("fast"))
	}))
	defer fast.Close()

	ordered, ok := orderURLsByDirectSpeed(t.Context(), []string{slow.URL, fast.URL})
	if !ok || len(ordered) != 2 || ordered[0] != fast.URL || ordered[1] != slow.URL {
		t.Fatalf("orderURLsByDirectSpeed = %v, ok=%v; want [%s %s]", ordered, ok, fast.URL, slow.URL)
	}
}

func TestUseWorkspaceGoDoesNotMutateManifestOnFailure(t *testing.T) {
	parent := t.TempDir()
	if err := Init(parent, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "atomic",
		GoVersion:     "1.26.11",
	}); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "atomic")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := UseWorkspaceGo(canceled, ws, "1.99.9", nil); err == nil {
		t.Fatal("expected UseWorkspaceGo with canceled context to fail")
	}
	m, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	if m.GoVersion != "1.26.11" {
		t.Fatalf("goairix.stack.yaml was mutated on failed UseWorkspaceGo: got %q, want 1.26.11", m.GoVersion)
	}
}

func TestNestedServiceGoResolutionAndClean(t *testing.T) {
	parent := t.TempDir()
	if err := Init(parent, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "nested",
		GoVersion:     "1.26.12",
	}); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "nested")
	svcDir := filepath.Join(ws, "services", "order")
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	proj, err := scaffold.NewProject(pack, "order", "example.com/nested/order", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
		writeTestFile(t, filepath.Join(svcDir, f), string(files[f].Data))
	}
	writeTestFile(t, filepath.Join(ws, ManifestFile), `schemaVersion: 2
name: nested
goVersion: 1.26.12
services:
  order:
    path: ./services/order
    ports:
      http: 18081
`)

	// WorkspaceTargetGoVersion must walk up from nested services/order to find goVersion 1.26.12.
	if got := WorkspaceTargetGoVersion(svcDir); got != "go1.26.12" {
		t.Fatalf("WorkspaceTargetGoVersion(%s) = %q, want go1.26.12", svcDir, got)
	}

	// SyncWorkspaceGoWork must reflect workspace goVersion 1.26.12 even when service go.mod is 1.26.11.
	workPath, _, err := SyncWorkspaceGoWork(ws)
	if err != nil {
		t.Fatal(err)
	}
	workRaw, err := os.ReadFile(workPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workRaw), "go 1.26.12") {
		t.Fatalf("expected go.work to reflect workspace goVersion 1.26.12:\n%s", string(workRaw))
	}

	// Create a fake private SDK under .go/ and bind it; nested service must get $(CURDIR)/../../.go/...
	platform := runtime.GOOS + "-" + runtime.GOARCH
	sdkDir := filepath.Join(ws, ".go", "go1.26.12."+platform)
	writeTestFile(t, filepath.Join(sdkDir, "bin", goExeName()), "stub")
	if err := SyncServiceLocalGoConfigs(ws, sdkDir); err != nil {
		t.Fatal(err)
	}
	mkRaw, err := os.ReadFile(filepath.Join(svcDir, ".goairix.local.mk"))
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := "GO_ROOT := $(CURDIR)/../../.go/go1.26.12." + platform
	if !strings.Contains(string(mkRaw), wantPrefix) {
		t.Fatalf("expected relocatable nested GO_ROOT %q, got:\n%s", wantPrefix, string(mkRaw))
	}

	// CleanWorkspaceGo(..., true) must delete the SDK AND clean up stale .goairix.local.mk.
	removed, err := CleanWorkspaceGo(t.Context(), ws, true)
	if err != nil || len(removed) != 1 {
		t.Fatalf("CleanWorkspaceGo(all=true) = %v, %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(svcDir, ".goairix.local.mk")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale .goairix.local.mk to be removed after CleanWorkspaceGo(all=true), err=%v", err)
	}
}

func TestVerifyTreeDynamicFallbackRequiresGoBinary(t *testing.T) {
	emptyDir := t.TempDir()
	var dynamic goRelease
	if err := dynamic.verifyTree(t.Context(), emptyDir); err == nil {
		t.Fatal("expected verifyTree without .dirhash to reject empty directory missing bin/go")
	}
}

func TestSyncWorkspaceGoWorkIncludesGateway(t *testing.T) {
	parent := t.TempDir()
	if err := Init(parent, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "gwonly",
		Gateway: &Gateway{
			Enabled: true,
			Path:    "./gateway",
			Listen:  "127.0.0.1:18080",
		},
	}); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "gwonly")
	writeTestFile(t, filepath.Join(ws, "gateway", "go.mod"), "module github.com/goairix/gateway\n\ngo 1.26.11\n")
	writeTestFile(t, filepath.Join(ws, "gateway", "gateway.yaml"), "server:\n  listen: 127.0.0.1:18080\n")
	writeTestFile(t, filepath.Join(ws, "gateway", "cmd", "gateway", "main.go"), "package main\nfunc main() {}\n")

	workPath, dirs, err := SyncWorkspaceGoWork(ws)
	if err != nil {
		t.Fatalf("SyncWorkspaceGoWork failed: %v", err)
	}
	if !slices.Contains(dirs, "./gateway") {
		t.Fatalf("expected ./gateway in go.work useDirs, got %v", dirs)
	}
	raw, err := os.ReadFile(workPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "./gateway") {
		t.Fatalf("go.work missing ./gateway:\n%s", string(raw))
	}
}
