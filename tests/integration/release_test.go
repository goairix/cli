package integration

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

// Keep only the caller's Go source/build caches. Installed generators, project
// state, global Git settings, GOENV and the user's template cache are isolated.
func releaseEnv(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	bin := t.TempDir()
	for _, name := range []string{"go", "gofmt", "git"} {
		target, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command("go", "env", "-json", "GOMODCACHE", "GOCACHE", "GOPROXY", "GOSUMDB", "GOPRIVATE")
	c.Env = append(os.Environ(), "GOWORK=off")
	b, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]string
	if err = json.Unmarshal(b, &settings); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"GOWORK=off", "GOTOOLCHAIN=go1.26.11", "GOENV=off", "GOBIN=" + filepath.Join(home, "global-bin"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Build", "GIT_COMMITTER_NAME=Build",
		"GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_EMAIL=test@example.org"}
	for k, v := range settings {
		env = append(env, k+"="+v)
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "TMPDIR", "SystemRoot"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func releaseCmd(t *testing.T, env []string, ok bool, dir, cmd string, args ...string) string {
	t.Helper()
	c := exec.CommandContext(t.Context(), cmd, args...)
	c.Dir = dir
	c.Env = env
	out, err := c.CombinedOutput()
	if (err == nil) != ok {
		t.Fatalf("%s %v: %v\n%s", filepath.Base(cmd), args, err, out)
	}
	return string(out)
}

// Install the generated service's developer tools into an isolated GOBIN.
func installDeveloperTools(t *testing.T, root string, env []string) string {
	t.Helper()
	bin := t.TempDir()
	for _, setting := range env {
		if path, ok := strings.CutPrefix(setting, "PATH="); ok {
			path = bin + string(os.PathListSeparator) + path
			releaseCmd(t, append(slices.Clone(env), "GOBIN="+bin, "PATH="+path), true, root, "make", "init")
			return path
		}
	}
	t.Fatal("missing PATH")
	return ""
}

func initDeveloperTools(t *testing.T, root string) {
	t.Helper()
	t.Setenv("PATH", installDeveloperTools(t, root, os.Environ()))
}

func trackedAndUntracked(t *testing.T, dir string) map[string]compatEntry {
	t.Helper()
	out := projectSnapshot(t, dir)
	for k := range out {
		if k == ".git" || strings.HasPrefix(k, ".git/") {
			delete(out, k)
		}
	}
	return out
}

func TestReleaseBinary(t *testing.T) {
	env := releaseEnv(t)
	out := t.TempDir()
	cli := filepath.Join(out, "cli")
	asset := filepath.Join(out, "goairix-templates.zip")
	releaseCmd(t, append(env, "GOBIN="+out), true, "../..", "go", "install", "github.com/goairix/cli")
	releaseCmd(t, env, true, "../..", "go", "run", "./cmd/templatepack", "-o", asset)
	sum := fmt.Sprintf("%x", sha256.Sum256(fileBytes(t, asset)))
	if !strings.Contains(releaseCmd(t, env, true, out, cli, "version"), sum) {
		t.Fatal("version omits the actual release SHA-256")
	}
	embedded, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	var previous map[string]compatEntry
	for attempt := 0; attempt < 2; attempt++ {
		parent := t.TempDir()
		toolCache := t.TempDir()
		env := append(env, "GOAIRIX_TOOL_CACHE="+toolCache)
		putBytes(t, filepath.Join(parent, "go.work"), []byte("an unrelated, invalid parent workspace\n"))
		args := []string{"new", "greeter-api", "--go-module", "corp.example/platform/greeter/v2", "--components", "grpc"}
		before := projectSnapshot(t, parent)
		preview := releaseCmd(t, env, true, parent, cli, append(args, "--dry-run")...)
		if !strings.Contains(preview, "scripts/hooks/pre-commit") || strings.Contains(preview, "scripts/tools/") {
			t.Fatal("preview must list the hooks and omit CLI tooling")
		}
		assertSameProject(t, before, projectSnapshot(t, parent))
		if entries, err := os.ReadDir(toolCache); err != nil || len(entries) != 0 {
			t.Fatalf("preview installed tools: %v, %v", entries, err)
		}
		releaseCmd(t, env, true, parent, cli, args...)
		dir := filepath.Join(parent, "greeter-api")
		p := readRecord(t, dir)
		if p.Template != embedded.Lock || p.Template.SHA256 != sum {
			t.Fatalf("release mismatch: %+v", p.Template)
		}
		render, err := embedded.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range render {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || info.Mode() != want.Mode {
				t.Fatalf("%s mode: %v %v", name, info, err)
			}
			if name != "go.mod" && name != "go.sum" && !bytes.Equal(fileBytes(t, filepath.Join(dir, name)), want.Data) {
				t.Fatalf("%s differs from release asset", name)
			}
		}
		created := trackedAndUntracked(t, dir)
		hello := "api/generated/go/proto/hello/v1/" + p.ProtoFilePrefix() + "_hello"
		for _, name := range []string{"internal/di/wire_gen.go", hello + ".pb.go", hello + "_grpc.pb.go"} {
			if _, ok := created[name]; !ok {
				t.Errorf("missing generated %s", name)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "scripts/tools")); !os.IsNotExist(err) {
			t.Fatalf("unexpected project tool directory: %v", err)
		}
		if attempt == 0 {
			previous = created
			releaseCmd(t, env, true, dir, "go", "test", "./...")
			dev := append(slices.Clone(env), "PATH="+installDeveloperTools(t, dir, env))
			releaseCmd(t, dev, true, dir, "make", "proto-gen", "wire")
			releaseCmd(t, dev, true, dir, "git", "add", "-A")
			releaseCmd(t, dev, true, dir, "git", "commit", "--allow-empty", "-m", "test: exercise release hooks")
			releaseCmd(t, dev, true, dir, "make", "proto-gen", "wire")
			if strings.TrimSpace(releaseCmd(t, dev, true, dir, "git", "status", "--porcelain")) != "" {
				t.Fatal("regenerating after first commit left changes")
			}
		} else {
			assertSameProject(t, previous, created)
		}
	}
	for _, s := range env {
		if dest, ok := strings.CutPrefix(s, "GOBIN="); ok {
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("generation touched global GOBIN: %v", err)
			}
		}
	}
}

func TestLockedTools(t *testing.T) {
	env := releaseEnv(t)
	toolCache := t.TempDir()
	env = append(env, "GOAIRIX_TOOL_CACHE="+toolCache)
	dir := t.TempDir()
	p, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Files {
		if !strings.HasPrefix(f.Source, "tooling/") {
			continue
		}
		dest := filepath.Join(dir, f.Target)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		data, err := fs.ReadFile(p.FS, f.Source)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dest, data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	putBytes(t, filepath.Join(dir, "go.mod"), []byte("module example.org/tool-check\n\ngo 1.26.11\n"))
	// Independent source modules carry both authenticated ZIP and go.mod records,
	// including tools that the selected application's module graph never imports.
	lock := string(fileBytes(t, filepath.Join(dir, "versions.lock")))
	sums := string(fileBytes(t, filepath.Join(dir, "source/go.sum")))
	for _, line := range strings.Split(lock, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 5 || fields[0] == "#" || fields[3] == "graph" {
			continue
		}
		if !strings.Contains(sums, fields[1]+" "+fields[2]+" "+fields[3]+"\n") ||
			!strings.Contains(sums, fields[1]+" "+fields[2]+"/go.mod h1:") {
			t.Fatalf("missing locked module checksums for %s", fields[0])
		}
	}
	const resolve = "./resolve.sh"
	wire := strings.TrimSpace(releaseCmd(t, env, true, dir, resolve, "wire"))
	if !strings.HasPrefix(wire, toolCache+string(os.PathSeparator)) {
		t.Fatalf("tool outside private cache: %s", wire)
	}
	provenance := releaseCmd(t, env, true, dir, "go", "version", "-m", wire)
	for _, v := range []string{"go1.26.11", "github.com/google/wire\tv0.7.0", "golang.org/x/tools\tv0.47.0"} {
		if !strings.Contains(provenance, v) {
			t.Fatalf("missing %q: %s", v, provenance)
		}
	}
	putBytes(t, wire, []byte("corrupt cached executable"))
	if out := releaseCmd(t, env, false, dir, resolve, "wire"); !strings.Contains(out, "corrupt tool cache") {
		t.Fatalf("unexpected corruption result: %s", out)
	}

	// Substitute a changed source archive in a private file proxy. The isolated
	// Go cache has never seen this version, so only the release's lock authenticates it.
	const module = "google.golang.org/protobuf"
	const version = "v1.36.10"
	dl := releaseCmd(t, env, true, dir, "go", "mod", "download", "-json", module+"@"+version)
	var mod struct{ Info, GoMod, Zip string }
	if err := json.Unmarshal([]byte(dl), &mod); err != nil {
		t.Fatal(err)
	}
	proxy := t.TempDir()
	versions := filepath.Join(proxy, module, "@v")
	if err := os.MkdirAll(versions, 0755); err != nil {
		t.Fatal(err)
	}
	putBytes(t, filepath.Join(versions, version+".info"), fileBytes(t, mod.Info))
	putBytes(t, filepath.Join(versions, version+".mod"), fileBytes(t, mod.GoMod))
	original, err := zip.OpenReader(mod.Zip)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = original.Close() }()
	var changed bytes.Buffer
	w := zip.NewWriter(&changed)
	found := false
	for _, f := range original.File {
		if !strings.HasSuffix(f.Name, "/README.md") || found {
			if err = w.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		src, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		dst, err := w.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(dst, src); err != nil {
			t.Fatal(err)
		}
		_ = src.Close()
		if _, err = io.WriteString(dst, "\nchanged after publication\n"); err != nil {
			t.Fatal(err)
		}
		found = true
	}
	if !found {
		t.Fatal("fixture archive has no README")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	putBytes(t, filepath.Join(versions, version+".zip"), changed.Bytes())
	cold := t.TempDir()
	env = append(env, "GOMODCACHE="+t.TempDir(), "GOFLAGS=-modcacherw", "GOSUMDB=off", "GOPROXY=file://"+filepath.ToSlash(proxy), "GOAIRIX_TOOL_CACHE="+cold)
	out := releaseCmd(t, env, false, dir, resolve, "protoc-gen-go")
	if !strings.Contains(strings.ToLower(out), "checksum mismatch") {
		t.Fatal(out)
	}
	err = filepath.WalkDir(cold, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("tampered source produced a cached tool: %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
