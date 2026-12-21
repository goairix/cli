package stackweb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func setupTestWorkspace(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'gc.auto=0' 'maintenance.auto=false'")
	t.Setenv("GIT_AUTHOR_NAME", "Web Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "web@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Web Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "web@example.org")

	parent := t.TempDir()
	m := stack.Manifest{
		SchemaVersion:  stack.CurrentSchemaVersion,
		Name:           "shop-web",
		GoModulePrefix: "example.com/shop",
		Infra: &stack.Infra{
			Etcd:  &stack.EtcdInfra{Enabled: true, UI: true},
			Redis: &stack.RedisInfra{Enabled: true},
		},
		Gateway: &stack.Gateway{
			Enabled:     true,
			Path:        "./gateway",
			Listen:      "127.0.0.1:8080",
			RoutePrefix: "/v1",
			Discovery:   "registry",
			ConfigMode:  "etcd",
		},
	}
	if err := stack.Init(parent, m); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, m.Name)

	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "billing", "example.com/shop/billing", []string{"http", "health", "redis", "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	if err := scaffold.Create(t.Context(), ws, p); err != nil {
		t.Fatal(err)
	}

	loaded, err := stack.Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	loaded.Services = map[string]stack.Service{
		"billing": {
			Path:  "./billing",
			Route: &stack.Route{Prefix: "/billing", StripPrefix: true},
		},
	}
	raw, err := yaml.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, stack.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestStackWebAPIsAndStaticAssets(t *testing.T) {
	ws := setupTestWorkspace(t)
	h, err := NewHandler(t.Context(), ws, Options{Lang: locale.Chinese, CLIVersion: "v1.2.0-test"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Static embedded assets
	for _, path := range []string{"/", "/styles.css", "/app.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s = %d (len=%d), want 200 non-empty", path, rec.Code, rec.Body.Len())
		}
	}

	// 2. Meta
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/meta = %d: %s", rec.Code, rec.Body.String())
	}
	var meta metaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Name != "shop-web" || meta.Lang != "zh" || meta.CLIVersion != "v1.2.0-test" {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	// 3. Overview
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview = %d: %s", rec.Code, rec.Body.String())
	}
	var ov overviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Status.Name != "shop-web" || len(ov.Status.Services) != 1 || ov.Status.Services[0].Alias != "billing" {
		t.Fatalf("unexpected overview status: %+v", ov.Status)
	}
	if len(ov.Routes.HTTPRoutes) != 1 || ov.Routes.HTTPRoutes[0].Prefix != "/billing" {
		t.Fatalf("unexpected routes: %+v", ov.Routes)
	}
	if len(ov.Consoles) < 2 {
		t.Fatalf("expected gateway + etcd consoles, got %+v", ov.Consoles)
	}
	edgeSet := map[string]bool{}
	for _, e := range ov.InfraEdges {
		edgeSet[e.From+"->"+e.To] = true
	}
	for _, want := range []string{"gateway->etcd", "billing->etcd", "billing->redis"} {
		if !edgeSet[want] {
			t.Errorf("overview infra_edges missing %q: %+v", want, ov.InfraEdges)
		}
	}

	// 4. Env
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/env?target=billing", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/env = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"alias":"billing"`) {
		t.Errorf("unexpected env payload: %s", rec.Body.String())
	}

	// 5. Check
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/check", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/check = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Errorf("expected check ok=true, got: %s", rec.Body.String())
	}

	// 6. Go toolchain
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/go", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/go = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"target_version"`) {
		t.Errorf("unexpected go payload: %s", rec.Body.String())
	}

	// 7. POST security guard
	reqNoHdr := httptest.NewRequest(http.MethodPost, "/api/actions/stop", strings.NewReader(`{"target":"billing"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqNoHdr)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing header POST = %d, want 403", rec.Code)
	}

	reqBadOrigin := httptest.NewRequest(http.MethodPost, "/api/actions/stop", strings.NewReader(`{"target":"billing"}`))
	reqBadOrigin.Header.Set("X-Goairix-Request", "1")
	reqBadOrigin.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqBadOrigin)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rec.Code)
	}

	// Unknown target stop must return 404
	reqUnknown := httptest.NewRequest(http.MethodPost, "/api/actions/stop", strings.NewReader(`{"target":"nonexistent"}`))
	reqUnknown.Header.Set("X-Goairix-Request", "1")
	reqUnknown.Header.Set("Origin", "http://127.0.0.1:18800")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqUnknown)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown target POST stop = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	// Valid local stop action on stopped service returns 200 OK
	reqValid := httptest.NewRequest(http.MethodPost, "/api/actions/stop", strings.NewReader(`{"target":"billing"}`))
	reqValid.Header.Set("X-Goairix-Request", "1")
	reqValid.Header.Set("Origin", "http://127.0.0.1:18800")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqValid)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("valid POST stop = %d: %s", rec.Code, rec.Body.String())
	}

	// browserURL rewrites wildcard bind hosts to 127.0.0.1
	for addr, want := range map[string]string{
		"127.0.0.1:18800": "http://127.0.0.1:18800",
		"0.0.0.0:18800":   "http://127.0.0.1:18800",
		"[::]:18800":      "http://127.0.0.1:18800",
		":18800":          "http://127.0.0.1:18800",
	} {
		if got := browserURL(addr); got != want {
			t.Errorf("browserURL(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestStackWebLogsSSEStreaming(t *testing.T) {
	ws := setupTestWorkspace(t)
	logDir := filepath.Join(ws, ".goairix", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(logDir, "billing.log")
	if err := os.WriteFile(logFile, []byte("2026-01-01 INFO server started\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h, err := NewHandler(ctx, ws, Options{Lang: locale.English})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ts.URL+"/api/logs/stream?target=billing&tail=10", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	gotInitial := false
	gotLive := false

	// Append a live error line shortly after subscribing.
	go func() {
		time.Sleep(350 * time.Millisecond)
		f, oerr := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0o644)
		if oerr == nil {
			_, _ = f.WriteString("2026-01-01 ERROR db connection failed\n")
			_ = f.Close()
		}
	}()

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if strings.Contains(payload, "server started") {
			gotInitial = true
		}
		if strings.Contains(payload, "db connection failed") && strings.Contains(payload, `"level":"error"`) {
			gotLive = true
			reqCancel()
			break
		}
	}
	if !gotInitial || !gotLive {
		t.Fatalf("SSE stream missing events: gotInitial=%v gotLive=%v", gotInitial, gotLive)
	}
}

func TestStackWebServeGracefulShutdownAndPortFallback(t *testing.T) {
	ws := setupTestWorkspace(t)

	// Occupy a free port to verify automatic port fallback when ExplicitListen=false.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ws, Options{
			Listen:         busy.Addr().String(),
			ExplicitListen: false,
			NoBrowser:      true,
			Lang:           locale.Chinese,
			Out:            &out,
		})
	}()

	time.Sleep(150 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve returned error on graceful shutdown: %v", err)
	}
	if !strings.Contains(out.String(), "Goairix Stack Web 管理控制台") {
		t.Fatalf("unexpected banner output:\n%s", out.String())
	}
}
