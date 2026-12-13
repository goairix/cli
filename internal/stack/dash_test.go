package stack

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goairix/cli/internal/locale"
)

func TestDashTUINavigationSearchAndActions(t *testing.T) {
	root := t.TempDir()
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra: &Infra{
			Etcd:     &EtcdInfra{Enabled: true, UI: true},
			Postgres: &PostgresInfra{Enabled: true, Port: 15432},
		},
		Gateway: &Gateway{Enabled: true, Listen: "127.0.0.1:8080"},
		Services: map[string]Service{
			"passport": {Path: "./passport", Route: &Route{Prefix: "/api/passport", StripPrefix: true}},
			"orders":   {Path: "./orders", Route: &Route{Prefix: "/api/orders", StripPrefix: true}},
		},
	}
	plan := WorkspacePlan{
		Manifest: m,
		Services: []ServicePlan{
			{Alias: "orders", Name: "orders", Binding: m.Services["orders"]},
			{Alias: "passport", Name: "passport", Binding: m.Services["passport"]},
		},
	}
	ports := AllocatedPorts{
		Etcd:     2379,
		EtcdUI:   18090,
		Postgres: 15432,
		Services: map[string]ServicePorts{
			"orders":   {HTTP: 15001, GRPC: 16001},
			"passport": {HTTP: 15002, GRPC: 16002},
		},
	}

	var out bytes.Buffer
	app := newDashApp(root, m, plan, ports, nil, locale.Chinese, &out, 0, false, false)

	var mu sync.Mutex
	var actions []string
	app.restartFn = func(_ context.Context, alias string) error {
		mu.Lock()
		actions = append(actions, "restart:"+alias)
		mu.Unlock()
		return nil
	}
	app.startFn = func(_ context.Context, alias string) error {
		mu.Lock()
		actions = append(actions, "start:"+alias)
		mu.Unlock()
		return nil
	}
	app.stopFn = func(_ context.Context, alias string) error {
		mu.Lock()
		actions = append(actions, "stop:"+alias)
		mu.Unlock()
		return nil
	}
	app.openFn = func(_ context.Context, target string) error {
		mu.Lock()
		actions = append(actions, "open:"+target)
		mu.Unlock()
		return nil
	}

	// Populate logs for orders & passport.
	app.appendLog("orders", "INFO order server listening on :15001")
	app.appendLog("passport", "ERROR db connection refused")
	app.appendLog("passport", "INFO login ok")

	// Initial frame renders header, sidebar, tabs, and logs.
	frame := app.renderFrame()
	for _, want := range []string{"goairix DASH | agent", "gateway", "orders", "passport", "postgres", "ERROR db connection refused"} {
		if !strings.Contains(frame, want) {
			t.Errorf("initial TUI frame missing %q", want)
		}
	}

	// Move down to gateway (1), then orders (2), then trigger stop/start/restart.
	app.handleEvent(t.Context(), parseKeyBytes([]byte{0x1b, '[', 'B'})) // down -> gateway
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'o'}))            // open gateway UI
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'j'}))            // down -> orders
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'x'}))            // stop orders
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'u'}))            // start orders
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'r'}))            // restart orders

	// Wait briefly for async goroutines.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(actions)
		mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotActions := append([]string(nil), actions...)
	mu.Unlock()
	for _, want := range []string{"open:gateway", "stop:orders", "start:orders", "restart:orders"} {
		found := false
		for _, a := range gotActions {
			if a == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing action %q in %v", want, gotActions)
		}
	}

	// Switch to ALL (0), search for "ERROR", toggle E (errors only).
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'0'}))
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'/'}))
	for _, ch := range "refused" {
		app.handleEvent(t.Context(), keyEvent{kind: "char", r: ch})
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'\r'}))
	searchFrame := app.renderFrame()
	if !strings.Contains(searchFrame, "refused") || strings.Contains(searchFrame, "login ok") {
		t.Fatalf("search filter did not narrow logs properly")
	}

	// Switch tabs: Routes, Env, Infra, Help overlay, then quit.
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'\t'}))
	if app.activeTab != tabRoutes {
		t.Fatalf("expected tabRoutes, got %v", app.activeTab)
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'i'}))
	if !strings.Contains(app.renderFrame(), "postgres") {
		t.Fatal("infra tab missing postgres")
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'?'}))
	if !strings.Contains(app.renderFrame(), "快捷键说明") {
		t.Fatal("help overlay missing Chinese title")
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{0x1b})) // close help
	if !app.handleEvent(t.Context(), parseKeyBytes([]byte{'q'})) {
		t.Fatal("q must request exit")
	}
}

func TestDashLogWrapHorizScrollTopJumpAndPager(t *testing.T) {
	root := t.TempDir()
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Services: map[string]Service{
			"passport": {Path: "./passport"},
		},
	}
	plan := WorkspacePlan{
		Manifest: m,
		Services: []ServicePlan{
			{Alias: "passport", Name: "passport", Binding: m.Services["passport"]},
		},
	}
	ports := AllocatedPorts{
		Services: map[string]ServicePorts{
			"passport": {HTTP: 15002, GRPC: 16002},
		},
	}

	var out bytes.Buffer
	app := newDashApp(root, m, plan, ports, nil, locale.Chinese, &out, 0, false, false)
	app.width = 80
	app.height = 20

	// Select passport (index 1).
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'1'}))

	longPayload := `{"level":"INFO","msg":"START_MARKER ` + strings.Repeat("abcdefghij", 12) + ` END_TAIL_MARKER"}`
	app.appendLog("passport", longPayload)

	// Default wrap=ON shows both start and far-right tail across wrapped rows.
	wrapFrame := app.renderFrame()
	if !strings.Contains(wrapFrame, "[WRAP]") {
		t.Fatalf("expected [WRAP] badge in default mode")
	}
	if !strings.Contains(wrapFrame, "START_MARKER") || !strings.Contains(wrapFrame, "END_TAIL_MARKER") {
		t.Fatalf("wrapped log view should preserve full line without truncation")
	}
	// Pressing pgup when content fits in viewport must NOT show a phantom [PAUSED] badge.
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'['}))
	if f := app.renderFrame(); strings.Contains(f, "[PAUSED") {
		t.Fatalf("unexpected PAUSED badge when logs fit in viewport")
	}

	// Toggle wrap OFF (`w`): right tail is clipped until scrolling horizontally (`>`).
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'w'}))
	nowrapFrame := app.renderFrame()
	if !strings.Contains(nowrapFrame, "[NOWRAP]") {
		t.Fatalf("expected [NOWRAP] badge after pressing w")
	}
	if strings.Contains(nowrapFrame, "END_TAIL_MARKER") {
		t.Fatalf("nowrap view at col 0 should clip far-right tail")
	}
	for range 8 {
		app.handleEvent(t.Context(), parseKeyBytes([]byte{'>'}))
	}
	scrolledFrame := app.renderFrame()
	if !strings.Contains(scrolledFrame, "[NOWRAP +") || !strings.Contains(scrolledFrame, "END_TAIL_MARKER") {
		t.Fatalf("horizontal scroll should reveal END_TAIL_MARKER")
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'<'}))
	if app.horizOff != 7*horizScrollStep {
		t.Fatalf("expected horizOff=%d, got %d", 7*horizScrollStep, app.horizOff)
	}

	// Turn wrap back ON and test g (top) / G (bottom) jump with many lines.
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'w'}))
	app.logs["passport"] = nil
	for i := 1; i <= 40; i++ {
		app.appendLog("passport", fmt.Sprintf("LINE_%02d payload", i))
	}
	_ = app.renderFrame() // populates maxScroll
	if app.maxScroll.Load() <= 0 {
		t.Fatalf("expected positive maxScroll for 40 log lines in 20-row viewport")
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'g'}))
	topFrame := app.renderFrame()
	if !strings.Contains(topFrame, "LINE_01") || !strings.Contains(topFrame, "[PAUSED -") {
		t.Fatalf("g should jump to oldest line LINE_01")
	}
	app.handleEvent(t.Context(), parseKeyBytes([]byte{'G'}))
	botFrame := app.renderFrame()
	if !strings.Contains(botFrame, "LINE_40") || !strings.Contains(botFrame, "[FOLLOW]") {
		t.Fatalf("G should return to newest line LINE_40 in FOLLOW mode")
	}

	// Press 'v' without log file shows toast instead of exiting.
	if app.handleEvent(t.Context(), parseKeyBytes([]byte{'v'})) {
		t.Fatalf("v should not exit when log file does not exist")
	}
	logPath := filepath.Join(root, ".goairix", "logs", "passport.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("full raw log\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if !app.handleEvent(t.Context(), parseKeyBytes([]byte{'v'})) {
		t.Fatalf("v should pause key loop to launch pager when log file exists")
	}
	if app.pagerPath != logPath {
		t.Fatalf("expected pagerPath=%q, got %q", logPath, app.pagerPath)
	}
}
