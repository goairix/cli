package stack

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func httpEchoMainSource(body string) string {
	return fmt.Sprintf(`package main

import (
	"bufio"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func main() {
	cfg := flag.String("config", "configs/config.yaml", "")
	flag.Parse()
	port := "8080"
	if f, err := os.Open(*cfg); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "port:") {
				port = strings.TrimSpace(strings.TrimPrefix(line, "port:"))
				break
			}
		}
		_ = f.Close()
	}
	http.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, %q)
	})
	if err := http.ListenAndServe("127.0.0.1:"+port, nil); err != nil {
		os.Exit(1)
	}
}
`, body)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitBufferContains(t *testing.T, b *syncBuffer, substr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), substr) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("buffer did not contain %q within %s (got=%q)", substr, timeout, b.String())
}

func pollHTTPBody(t *testing.T, url, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			last = string(b)
			if last == want {
				return
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("GET %s did not return %q within %s (last=%q)", url, want, timeout, last)
}

func TestRunSingleDevHotReloadAndBuildFailureRecovery(t *testing.T) {
	dir := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "demo", "example.com/demo", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	port := 0
	for candidate := 19100; candidate < 19200; candidate++ {
		if portAvailable(candidate) {
			port = candidate
			break
		}
	}
	if port == 0 {
		t.Fatal("no free port found")
	}
	writeTestFile(t, filepath.Join(dir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
	writeTestFile(t, filepath.Join(dir, "go.mod"), "module example.com/demo\n\ngo 1.26.11\n")
	writeTestFile(t, filepath.Join(dir, "configs/config.yaml"), fmt.Sprintf("app:\n  name: demo\nserver:\n  http:\n    enabled: true\n    host: 127.0.0.1\n    port: %d\n", port))
	writeTestFile(t, filepath.Join(dir, "main.go"), httpEchoMainSource("v1"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out, errOut syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- RunSingleDev(ctx, dir, DevOptions{}, locale.English, &out, &errOut)
	}()

	const reloadTimeout = 30 * time.Second
	url := fmt.Sprintf("http://127.0.0.1:%d/version", port)
	pollHTTPBody(t, url, "v1", reloadTimeout)

	// Trigger hot reload to v2.
	writeTestFile(t, filepath.Join(dir, "main.go"), httpEchoMainSource("v2"))
	pollHTTPBody(t, url, "v2", reloadTimeout)

	// Introduce syntax error; wait for the failed rebuild before continuing, and confirm v2 stays running.
	writeTestFile(t, filepath.Join(dir, "main.go"), "package main\nfunc broken( {\n")
	waitBufferContains(t, &errOut, "Build failed", reloadTimeout)
	pollHTTPBody(t, url, "v2", 5*time.Second)

	// Fix syntax error to v3; hot reload must recover cleanly.
	writeTestFile(t, filepath.Join(dir, "main.go"), httpEchoMainSource("v3"))
	pollHTTPBody(t, url, "v3", reloadTimeout)

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunSingleDev returned error: %v", err)
	}
}

func TestUpExcludeStopsExcludedServiceOnly(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := Init(base, Manifest{SchemaVersion: CurrentSchemaVersion, Name: "ws"}); err != nil {
		t.Fatal(err)
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	addEchoSvc := func(alias string) {
		t.Helper()
		svcDir := filepath.Join(root, alias)
		p, err := scaffold.NewProject(pack, alias, "example.com/ws/"+alias, []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(svcDir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
		writeTestFile(t, filepath.Join(svcDir, "go.mod"), "module example.com/ws/"+alias+"\n\ngo 1.26.11\n")
		writeTestFile(t, filepath.Join(svcDir, "configs/config.yaml"), "app:\n  name: "+alias+"\nserver:\n  http:\n    enabled: true\n    host: 127.0.0.1\n    port: 8080\n")
		writeTestFile(t, filepath.Join(svcDir, "main.go"), httpEchoMainSource(alias))
		if err := AddService(t.Context(), root, alias, alias, false); err != nil {
			t.Fatal(err)
		}
	}
	addEchoSvc("alpha")
	addEchoSvc("beta")
	defer func() { _ = Down(t.Context(), root, true, locale.English, io.Discard) }()

	if err := Up(t.Context(), root, UpOptions{}, locale.English, io.Discard); err != nil {
		t.Fatal(err)
	}
	// Now exclude alpha so IDE can take it over; beta must stay running!
	if err := Up(t.Context(), root, UpOptions{Exclude: []string{"alpha"}}, locale.English, io.Discard); err != nil {
		t.Fatal(err)
	}
	st, err := CollectStatus(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	byAlias := map[string]ServiceStatus{}
	for _, s := range st.Services {
		byAlias[s.Alias] = s
	}
	if byAlias["alpha"].Running || !byAlias["beta"].Running {
		t.Fatalf("expected alpha stopped and beta running, got alpha=%+v beta=%+v", byAlias["alpha"], byAlias["beta"])
	}
	// Verify alpha's runtime config was still synthesized for IDE debugging.
	env, err := ResolveServiceEnv(root, "alpha")
	if err != nil || !strings.HasSuffix(env.ConfigPath, "alpha.yaml") {
		t.Fatalf("expected synthesized config for excluded alpha: %+v %v", env, err)
	}
}
