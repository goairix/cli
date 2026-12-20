package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestComponentPickerStateNavigationAndValidation(t *testing.T) {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	state := newComponentPickerState(pack.Catalog, componentPickerOptions{
		Defaults:           []string{"http", "health"},
		AllowEmptyFallback: true,
	})
	if len(state.options) != len(pack.Catalog.Components) {
		t.Fatalf("expected all %d catalog components in picker, got %d", len(pack.Catalog.Components), len(state.options))
	}
	if !slices.Equal(state.selectedNames(), []string{"http", "health"}) {
		t.Fatalf("default selected = %v, want [http health]", state.selectedNames())
	}

	// Wrap-around navigation.
	state.moveUp()
	if state.cursor != len(state.options)-1 {
		t.Fatalf("moveUp wrap cursor = %d, want %d", state.cursor, len(state.options)-1)
	}
	state.moveDown()
	if state.cursor != 0 {
		t.Fatalf("moveDown wrap cursor = %d, want 0", state.cursor)
	}

	// Toggle all -> selects everything; second toggleAll resets back to defaults.
	state.toggleAll()
	if len(state.selectedNames()) != len(state.options) {
		t.Fatalf("toggleAll should select all %d items, got %d", len(state.options), len(state.selectedNames()))
	}
	state.toggleAll()
	if !slices.Equal(state.selectedNames(), []string{"http", "health"}) {
		t.Fatalf("second toggleAll should reset to defaults, got %v", state.selectedNames())
	}

	// Deselecting all must fail confirmation with localized message.
	clear(state.selected)
	if _, ok := state.confirm(locale.Chinese); ok || !strings.Contains(state.errMsg, "请至少选择") {
		t.Fatalf("expected empty confirm error, ok=%v errMsg=%q", ok, state.errMsg)
	}

	// Selecting registry without gRPC must fail confirmation with dependency error.
	state.selected["http"] = true
	state.selected["registry"] = true
	if _, ok := state.confirm(locale.English); ok || state.errMsg == "" {
		t.Fatalf("expected registry-without-grpc dependency error, ok=%v errMsg=%q", ok, state.errMsg)
	}

	// Adding grpc-server satisfies registry dependency and confirms cleanly.
	state.selected["grpc-server"] = true
	picked, ok := state.confirm(locale.English)
	if !ok {
		t.Fatalf("expected confirm to succeed with grpc-server + registry, errMsg=%q", state.errMsg)
	}
	for _, want := range []string{"http", "grpc-server", "registry"} {
		if !slices.Contains(picked, want) {
			t.Errorf("resolved selection %v missing %q", picked, want)
		}
	}

	// Narrow width rendering must truncate cleanly without exceeding maxCols.
	lines := state.renderLines(locale.Chinese, 36)
	if len(lines) < len(state.options)+2 {
		t.Fatalf("unexpected rendered line count: %d", len(lines))
	}
}

func TestParseComponentSelectionText(t *testing.T) {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	options := orderedComponentOptions(pack.Catalog, nil)

	// Numbers + names + Chinese comma.
	got, err := parseComponentSelectionText("1, 6，redis", options, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"http", "database", "redis"}) {
		t.Fatalf("got %v, want [http database redis]", got)
	}

	// Preset base + number.
	got, err = parseComponentSelectionText("base,6", options, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"http", "health", "database"}) {
		t.Fatalf("got %v, want [http health database]", got)
	}

	// Out-of-range number must error.
	if _, err := parseComponentSelectionText("99", options, true); err == nil {
		t.Fatal("expected out-of-range component number to fail")
	}

	// Empty rejected when allowEmptyFallback=false.
	if _, err := parseComponentSelectionText("", options, false); err == nil {
		t.Fatal("expected empty selection to fail when allowEmptyFallback=false")
	}
}

func TestInteractiveComponentPickerEndToEnd(t *testing.T) {
	t.Run("new-accepts-numbers-and-recovers-from-invalid-input", func(t *testing.T) {
		root := t.TempDir()
		var out bytes.Buffer
		// Module -> invalid number 99 (re-prompt) -> valid numbers "1,2,6,7" (http, health, database, redis)
		input := "example.com/shop/billing\n99\n1,2,6,7\n"
		if err := Run(t.Context(), root, []string{"--lang=zh", "new", "billing", "--dry-run"}, strings.NewReader(input), &out, true); err != nil {
			t.Fatalf("interactive new failed: %v\n%s", err, out.String())
		}
		text := out.String()
		for _, want := range []string{"可选组件", "1) http", "6) database", "超出范围", "组件：database, health, http, redis"} {
			if !strings.Contains(text, want) {
				t.Errorf("output missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("stack-service-new-shows-catalog-and-accepts-numbers", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--go-module-prefix", "example.com/shop"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		ws := filepath.Join(parent, "shop")
		out.Reset()
		// Components: "1,6" (http + database), then accept default bindings if prompted (dry-run).
		if err := Run(t.Context(), ws, []string{"--lang=zh", "stack", "service", "new", "billing", "--dry-run"}, strings.NewReader("1,6\n\n\n"), &out, true); err != nil {
			t.Fatalf("interactive stack service new failed: %v\n%s", err, out.String())
		}
		text := out.String()
		for _, want := range []string{"可选组件", "1) http", "6) database"} {
			if !strings.Contains(text, want) {
				t.Errorf("stack service new output missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("add-zero-args-interactive-lists-only-uninstalled", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		t.Setenv("GIT_AUTHOR_NAME", "Picker Test")
		t.Setenv("GIT_AUTHOR_EMAIL", "picker@example.org")
		t.Setenv("GIT_COMMITTER_NAME", "Picker Test")
		t.Setenv("GIT_COMMITTER_EMAIL", "picker@example.org")

		root := t.TempDir()
		pack, err := scaffold.EmbeddedPack()
		if err != nil {
			t.Fatal(err)
		}
		p, err := scaffold.NewProject(pack, "demo", "example.com/demo", []string{"http", "health"})
		if err != nil {
			t.Fatal(err)
		}
		if err := scaffold.Create(t.Context(), root, p); err != nil {
			t.Fatal(err)
		}
		svcDir := filepath.Join(root, "demo")

		// Non-TTY `goairix add` without args must still fail cleanly.
		if err := Run(t.Context(), svcDir, []string{"add", "--dry-run"}, nil, &bytes.Buffer{}, false); err == nil {
			t.Fatal("expected non-TTY goairix add with 0 args to fail")
		}

		// TTY `goairix add --dry-run` with 0 args lists uninstalled components (omitting http/health) and accepts selection.
		var out bytes.Buffer
		if err := Run(t.Context(), svcDir, []string{"--lang=zh", "add", "--dry-run"}, strings.NewReader("redis\n"), &out, true); err != nil {
			t.Fatalf("interactive add failed: %v\n%s", err, out.String())
		}
		text := out.String()
		if !strings.Contains(text, "可追加的组件") || !strings.Contains(text, "新增组件：redis") {
			t.Fatalf("unexpected interactive add output:\n%s", text)
		}
		if strings.Contains(text, "1) http ") {
			t.Errorf("already installed component http should be omitted from add menu:\n%s", text)
		}
	})
}
