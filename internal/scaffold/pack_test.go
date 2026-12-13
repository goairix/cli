package scaffold

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

const testCommit = "4a41d073c3f2ecb35a0298eec2a35e41a081f5e1"

func sampleFiles(t *testing.T) fstest.MapFS {
	t.Helper()
	m := Manifest{Format: 1, Version: "v0.0.8", AppCommit: testCommit, Catalog: Catalog{Entries: []string{"http"}, Components: map[string]Component{"http": {}}}, Files: []PackFile{{Source: "base/readme.tmpl", Target: "readme", Component: "base", Mode: 0644}}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{"manifest.json": {Data: b}, "base/readme.tmpl": {Data: []byte("old pack {{.Name}}")}}
}

func samplePack(t *testing.T) ([]byte, TemplateLock) {
	t.Helper()
	var b bytes.Buffer
	if err := WritePack(&b, sampleFiles(t)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), TemplateLock{Version: "v0.0.8", AppCommit: testCommit, SHA256: fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))}
}

func TestReleasePackIdentity(t *testing.T) {
	p, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	var a, b, checkout bytes.Buffer
	if err := WritePack(&checkout, os.DirFS("templates")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []io.Writer{&a, &b} {
		if err = WritePack(w, p.FS); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), checkout.Bytes()) || !bytes.Equal(a.Bytes(), b.Bytes()) || fmt.Sprintf("%x", sha256.Sum256(a.Bytes())) != p.Lock.SHA256 {
		t.Fatal("embedded zip digest differs from re-packed archive")
	}
	out := filepath.Join(t.TempDir(), "goairix-templates.zip")
	cmd := exec.Command("go", "run", "../../cmd/templatepack", "-tag", p.Version, "-o", out)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(a.Bytes(), got) {
		t.Fatalf("release archive differs from embedded archive: %v", err)
	}
	if err := exec.Command("go", "run", "../../cmd/templatepack", "-tag", "v0.0.0", "-o", out).Run(); err == nil {
		t.Fatal("accepted mismatched release tag")
	}
}

func TestPublicV030ProjectLock(t *testing.T) {
	lock := TemplateLock{Version: "v0.3.0", SHA256: legacy030Digest, AppCommit: "5893996e1a64852f45ae20b6871c43b9f356f449"}
	p, err := ResolvePack(t.Context(), lock)
	if err != nil || p.Lock != lock {
		t.Fatalf("resolve published project lock: %v", err)
	}
	lock.AppCommit = strings.Repeat("0", 40)
	if _, err := ResolvePack(t.Context(), lock); err == nil {
		t.Fatal("accepted an incorrect app commit")
	}
}

func TestEmbeddedFilesAndModes(t *testing.T) {
	p, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]fs.FileMode{".env.example": 0644, ".gitignore": 0644, ".golangci.yml": 0644, "AGENTS.md": 0644, "scripts/hooks/pre-commit": 0755, "scripts/hooks/commit-msg": 0755, "scripts/install-hooks.sh": 0755, "scripts/install-hooks.cmd": 0644}
	for _, f := range p.Files {
		if f.Target == ".env" {
			t.Fatal("real .env in pack")
		}
		mode, ok := expected[f.Target]
		if !ok {
			continue
		}
		info, err := fs.Stat(p.FS, f.Source)
		if err != nil || info.Mode() != mode || f.Mode != mode {
			t.Fatalf("%+v: mode %v, err %v", f, info, err)
		}
		delete(expected, f.Target)
	}
	if len(expected) > 0 {
		t.Errorf("missing required files: %v", expected)
	}
}

type packTransport func(*http.Request) (*http.Response, error)

func (fn packTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestResolvePack(t *testing.T) {
	data, lock := samplePack(t)
	var count atomic.Int64
	client := &http.Client{Transport: packTransport(func(r *http.Request) (*http.Response, error) {
		count.Add(1)
		if r.URL.String() != "https://github.com/goairix/cli/releases/download/v0.0.8/goairix-templates.zip" {
			t.Errorf("wrong URL: %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	cache := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			p, err := resolveCachedPack(context.Background(), client, cache, lock)
			if err != nil {
				t.Error(err)
				return
			}
			body, err := fs.ReadFile(p.FS, "base/readme.tmpl")
			if err != nil || !bytes.Equal(body, []byte("old pack {{.Name}}")) || p.Lock != lock {
				t.Errorf("wrong pack %v, %v", p.Lock, err)
			}
		})
	}
	wg.Wait()
	if n := count.Load(); n != 1 {
		t.Fatalf("concurrent miss: %d requests", n)
	}
	p, err := resolveCachedPack(context.Background(), client, cache, lock)
	if err != nil || p.Lock != lock || count.Load() != 1 {
		t.Fatalf("hot cache requested download: %v", err)
	}
	cacheFile := filepath.Join(cache, lock.SHA256+".zip")
	if err = os.WriteFile(cacheFile, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = resolveCachedPack(context.Background(), client, cache, lock); err == nil || !strings.Contains(err.Error(), cacheFile) || count.Load() != 1 {
		t.Fatalf("corrupt cache accepted/refetched: %v", err)
	}
	for _, tc := range []struct {
		name   string
		data   []byte
		status int
		change func(*TemplateLock)
	}{
		{"offline", nil, 404, nil}, {"interrupted", data[:len(data)/2], 200, nil}, {"bad checksum", []byte("bad"), 200, nil},
		{"wrong app commit", data, 200, func(l *TemplateLock) { l.AppCommit = strings.Repeat("4", 40) }},
		{"wrong tag", data, 200, func(l *TemplateLock) { l.Version = "v0.0.7" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			l := lock
			if tc.change != nil {
				tc.change(&l)
			}
			c := &http.Client{Transport: packTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(bytes.NewReader(tc.data))}, nil
			})}
			if _, err := resolveCachedPack(context.Background(), c, dir, l); err == nil {
				t.Fatal("accepted incorrect history")
			}
			list, err := os.ReadDir(dir)
			if err != nil || len(list) != 0 {
				t.Fatalf("invalid download entered cache: %v %v", list, err)
			}
		})
	}
}

func TestPackRejectsUnlistedFilesAndUnsafePaths(t *testing.T) {
	files := sampleFiles(t)
	files["base/unlisted"] = &fstest.MapFile{}
	if err := WritePack(io.Discard, files); err == nil {
		t.Fatal("accepted unlisted input")
	}
	for _, name := range []string{"../outside", "base/.env", "base/.git/config", "base/x\\y", "base/foo.", "base/con", "base/../../outside", "base/.goairix.yaml", "base/.ENV.tmpl", "base/.git./hooks/x"} {
		files := sampleFiles(t)
		var m Manifest
		if err := json.Unmarshal(files["manifest.json"].Data, &m); err != nil {
			t.Fatal(err)
		}
		m.Files[0].Source = name
		m.Files[0].Target = strings.TrimSuffix(strings.TrimPrefix(name, "base/"), ".tmpl")
		files["manifest.json"].Data, _ = json.Marshal(m)
		delete(files, "base/readme.tmpl")
		files[name] = &fstest.MapFile{}
		if err := WritePack(io.Discard, files); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, change := range []string{"symlink", "duplicate", "unsupported format", "wrong mode", "crc"} {
		t.Run(change, func(t *testing.T) {
			files := sampleFiles(t)
			var b bytes.Buffer
			w := zip.NewWriter(&b)
			for _, name := range []string{"manifest.json", "base/readme.tmpl"} {
				h := &zip.FileHeader{Name: name}
				h.SetMode(0644)
				if name != "manifest.json" && change == "symlink" {
					h.SetMode(fs.ModeSymlink | 0777)
				}
				if name != "manifest.json" && change == "wrong mode" {
					h.SetMode(0755)
				}
				data := files[name].Data
				if name == "manifest.json" && change == "unsupported format" {
					data = bytes.Replace(data, []byte(`"format":1`), []byte(`"format":99`), 1)
				}
				f, err := w.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.Write(data); err != nil {
					t.Fatal(err)
				}
				if name != "manifest.json" && change == "duplicate" {
					dup := *h
					if _, err := w.CreateHeader(&dup); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			payload := b.Bytes()
			if change == "crc" {
				payload = bytes.Replace(payload, []byte("old pack"), []byte("bad pack"), 1)
			}
			l := TemplateLock{Version: "v0.0.8", AppCommit: testCommit, SHA256: fmt.Sprintf("%x", sha256.Sum256(payload))}
			if _, err := readPack(payload, l); err == nil {
				t.Fatal("accepted invalid payload")
			}
		})
	}
}

func TestConditionalGoSourceRequiresFormatTwo(t *testing.T) {
	source := "base/adapter.go.tmpl"
	pack := &Pack{
		Manifest: Manifest{
			Format: 2, Version: "v0.2.0", AppCommit: testCommit,
			Catalog: Catalog{Entries: []string{"http"}, Components: map[string]Component{"http": {}, "redis": {}}},
			Files:   []PackFile{{source, "adapter.go", "base", 0644}},
		},
		Lock: TemplateLock{Version: "v0.2.0", SHA256: strings.Repeat("a", 64), AppCommit: testCommit},
		FS:   fstest.MapFS{source: {Data: []byte("{{if .Has \"redis\"}}package adapter{{end}}")}},
	}
	project, err := NewProject(pack, "api", "example.com/api", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["adapter.go"]; ok {
		t.Fatal("disabled adapter was emitted")
	}
	pack.Format = 1
	files, err = pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["adapter.go"]; !ok {
		t.Fatal("format 1 must retain its original empty file")
	}
}

func TestEmbeddedPackCached(t *testing.T) {
	first, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	second, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	if first.Lock != second.Lock {
		t.Fatalf("lock mismatch: %+v vs %+v", first.Lock, second.Lock)
	}
	if first.FS != second.FS {
		t.Fatal("expected EmbeddedPack to reuse cached zip.Reader")
	}
	if first == second {
		t.Fatal("expected EmbeddedPack to return distinct shallow copies")
	}
}

func TestResolvePackMirrorAndProxy(t *testing.T) {
	data, lock := samplePack(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+lock.Version+"/"+releaseAsset {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	// Reject insecure non-localhost HTTP mirror URLs and URLs with query/fragment.
	for _, bad := range []string{
		"http://mirror.example.com/releases",
		"https://mirror.example.com/releases?token=1",
		"https://mirror.example.com/releases#frag",
	} {
		t.Setenv(releaseBaseEnvVar, bad)
		if _, _, err := resolveReleaseBase(); err == nil {
			t.Fatalf("expected invalid mirror URL %q to be rejected", bad)
		}
	}

	// Localhost HTTP mirror works end-to-end with SHA-256 verification.
	t.Setenv(releaseBaseEnvVar, srv.URL)
	baseStr, baseURL, err := resolveReleaseBase()
	if err != nil {
		t.Fatalf("resolveReleaseBase: %v", err)
	}
	client, err := newReleaseClient(ContextWithProxy(t.Context(), ""), baseURL)
	if err != nil {
		t.Fatalf("newReleaseClient: %v", err)
	}
	// Custom mirror client must NOT allow redirecting away to public GitHub.
	ghReq, _ := http.NewRequest(http.MethodGet, "https://github.com/goairix/cli", nil)
	if err := client.CheckRedirect(ghReq, []*http.Request{ghReq}); err == nil {
		t.Fatal("custom mirror client unexpectedly allowed redirect to github.com")
	}
	pack, err := resolveCachedPackFromBase(t.Context(), client, baseStr, t.TempDir(), lock)
	if err != nil {
		t.Fatalf("resolveCachedPackFromBase: %v", err)
	}
	if pack.Lock != lock {
		t.Fatalf("resolved lock = %+v, want %+v", pack.Lock, lock)
	}

	// ContextWithProxy configures explicit HTTP proxy on transport.
	proxied, err := newReleaseClient(ContextWithProxy(t.Context(), "http://127.0.0.1:7890"), baseURL)
	if err != nil {
		t.Fatalf("newReleaseClient with proxy: %v", err)
	}
	tr, ok := proxied.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatalf("expected proxy function on transport")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://github.com/goairix/cli", nil)
	gotProxy, err := tr.Proxy(req)
	if err != nil || gotProxy == nil || gotProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("transport proxy = (%v, %v), want http://127.0.0.1:7890", gotProxy, err)
	}
}
