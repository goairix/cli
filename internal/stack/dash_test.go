package stack

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestDashControllerHotkeys(t *testing.T) {
	var out bytes.Buffer
	var restarted []string
	statusCalled := 0
	routesCalled := 0

	ctrl := newDashController(t.TempDir(), []string{"passport", "orders", "gateway"}, locale.Chinese, &out, false)
	ctrl.restartFn = func(_ context.Context, alias string) error {
		restarted = append(restarted, alias)
		return nil
	}
	ctrl.statusFn = func(_ context.Context) error {
		statusCalled++
		return nil
	}
	ctrl.routesFn = func() error {
		routesCalled++
		return nil
	}

	if ctrl.handleKey(t.Context(), 'h') {
		t.Fatal("help key should not quit")
	}
	if !strings.Contains(out.String(), "[控制台]") {
		t.Fatalf("expected Chinese help banner, got:\n%s", out.String())
	}

	// Cycle filter: all -> passport -> orders
	ctrl.handleKey(t.Context(), 'f')
	if got := ctrl.currentFilter(); got != "passport" {
		t.Fatalf("filter after first f = %q, want passport", got)
	}
	if !ctrl.shouldDisplay("passport") || ctrl.shouldDisplay("orders") {
		t.Fatal("filter display predicate failed")
	}

	// Restart while filtered to passport -> only passport restarts
	ctrl.handleKey(t.Context(), 'r')
	if len(restarted) != 1 || restarted[0] != "passport" {
		t.Fatalf("expected only passport restarted, got %v", restarted)
	}

	// Direct number jump to 3 (gateway), then 0 (all)
	ctrl.handleKey(t.Context(), '3')
	if got := ctrl.currentFilter(); got != "gateway" {
		t.Fatalf("filter after '3' = %q, want gateway", got)
	}
	ctrl.handleKey(t.Context(), '0')
	if got := ctrl.currentFilter(); got != "" {
		t.Fatalf("filter after '0' = %q, want empty (all)", got)
	}

	// Status & routes triggers
	ctrl.handleKey(t.Context(), 's')
	ctrl.handleKey(t.Context(), 't')
	if statusCalled != 1 || routesCalled != 1 {
		t.Fatalf("statusCalled=%d routesCalled=%d, want 1 and 1", statusCalled, routesCalled)
	}

	// Quit key
	if !ctrl.handleKey(t.Context(), 'q') {
		t.Fatal("q should request quit")
	}
}
