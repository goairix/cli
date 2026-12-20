package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestSinglePickerStateAndFallback(t *testing.T) {
	items := []pickerItem{
		{Value: "goland", Label: "goland", DescEn: "GoLand config", DescZh: "GoLand 配置"},
		{Value: "vscode", Label: "vscode", DescEn: "VS Code config", DescZh: "VS Code 配置"},
		{Value: "all", Label: "all", DescEn: "Both", DescZh: "全部"},
	}

	state := newSinglePickerState("Select IDE", "选择 IDE", items, 99)
	if state.cursor != 0 {
		t.Fatalf("out-of-range defaultIdx should clamp to 0, got %d", state.cursor)
	}
	state.moveUp()
	if state.current().Value != "all" {
		t.Fatalf("moveUp wrap = %q, want all", state.current().Value)
	}
	state.moveDown()
	if state.current().Value != "goland" {
		t.Fatalf("moveDown wrap = %q, want goland", state.current().Value)
	}
	lines := state.renderLines(locale.Chinese, 40)
	if len(lines) != len(items)+1 {
		t.Fatalf("rendered %d lines, want %d", len(lines), len(items)+1)
	}

	t.Run("select-by-number-after-invalid", func(t *testing.T) {
		var out bytes.Buffer
		in := strings.NewReader("99\n2\n")
		readLine := newPromptReader(t.Context(), locale.Chinese, in, &out)
		picked, err := selectSingleOption(
			t.Context(), locale.Chinese,
			"Select IDE", "选择 IDE",
			"IDE", "IDE",
			items, 0, in, &out, readLine,
		)
		if err != nil {
			t.Fatal(err)
		}
		if picked.Value != "vscode" {
			t.Fatalf("picked = %q, want vscode", picked.Value)
		}
		if !strings.Contains(out.String(), "请输入 1 到 3 的编号") {
			t.Errorf("expected range error hint in output:\n%s", out.String())
		}
	})

	t.Run("select-default-on-empty", func(t *testing.T) {
		var out bytes.Buffer
		in := strings.NewReader("\n")
		readLine := newPromptReader(t.Context(), locale.English, in, &out)
		picked, err := selectSingleOption(
			t.Context(), locale.English,
			"Select IDE", "选择 IDE",
			"", "",
			items, 1, in, &out, readLine,
		)
		if err != nil {
			t.Fatal(err)
		}
		if picked.Value != "vscode" {
			t.Fatalf("picked = %q, want default vscode", picked.Value)
		}
	})

	t.Run("select-by-value", func(t *testing.T) {
		var out bytes.Buffer
		in := strings.NewReader("ALL\n")
		readLine := newPromptReader(t.Context(), locale.English, in, &out)
		picked, err := selectSingleOption(
			t.Context(), locale.English,
			"Select IDE", "选择 IDE",
			"", "",
			items, 0, in, &out, readLine,
		)
		if err != nil {
			t.Fatal(err)
		}
		if picked.Value != "all" {
			t.Fatalf("picked = %q, want all", picked.Value)
		}
	})
}

func TestStackNoArgInteractivePickers(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Picker Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "picker@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Picker Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "picker@example.org")

	parent := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--go-module-prefix", "example.com/shop"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "shop")

	// Scaffold two real services and register them in the manifest so ide/go/remove all work end-to-end.
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	m, err := stack.Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"billing", "order"} {
		p, err := scaffold.NewProject(pack, name, "example.com/shop/"+name, []string{"http", "health"})
		if err != nil {
			t.Fatal(err)
		}
		if err := scaffold.Create(t.Context(), ws, p); err != nil {
			t.Fatal(err)
		}
	}
	m.Services = map[string]stack.Service{
		"billing": {Path: "./billing"},
		"order":   {Path: "./order"},
	}
	raw, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, stack.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("non-tty-still-requires-args", func(t *testing.T) {
		for _, argv := range [][]string{
			{"stack", "ide"},
			{"stack", "restart"},
			{"stack", "shell"},
			{"stack", "service", "remove"},
			{"stack", "go", "use"},
		} {
			if err := Run(t.Context(), ws, argv, nil, &bytes.Buffer{}, false); err == nil {
				t.Errorf("expected non-TTY %v to fail with usage error", argv)
			}
		}
	})

	t.Run("stack-ide-no-arg-selects-vscode", func(t *testing.T) {
		var buf bytes.Buffer
		if err := Run(t.Context(), ws, []string{"--lang=zh", "stack", "ide"}, strings.NewReader("2\n"), &buf, true); err != nil {
			t.Fatalf("interactive stack ide failed: %v\n%s", err, buf.String())
		}
		if _, err := os.Stat(filepath.Join(ws, ".vscode", "launch.json")); err != nil {
			t.Fatalf("expected .vscode/launch.json to be generated: %v", err)
		}
		if !strings.Contains(buf.String(), "选择目标 IDE") {
			t.Errorf("expected IDE picker header in output:\n%s", buf.String())
		}
	})

	t.Run("stack-shell-no-arg-errors-when-no-middleware-enabled", func(t *testing.T) {
		var buf bytes.Buffer
		err := Run(t.Context(), ws, []string{"--lang=zh", "stack", "shell"}, strings.NewReader("\n"), &buf, true)
		if err == nil || !strings.Contains(err.Error(), "未启用可进入交互终端的中间件") {
			t.Fatalf("expected missing-middleware error, got %v", err)
		}
	})

	t.Run("stack-go-use-no-arg-selects-system", func(t *testing.T) {
		var buf bytes.Buffer
		if err := Run(t.Context(), ws, []string{"--lang=zh", "stack", "go", "use"}, strings.NewReader("system\n"), &buf, true); err != nil {
			t.Fatalf("interactive stack go use failed: %v\n%s", err, buf.String())
		}
		if !strings.Contains(buf.String(), "选择工作区 Go 工具链") {
			t.Errorf("expected Go toolchain picker header:\n%s", buf.String())
		}
		cfg, ok, err := stack.LoadWorkspaceGoConfig(ws)
		if err != nil {
			t.Fatal(err)
		}
		if !ok || cfg.Mode != stack.GoModeSystem {
			t.Fatalf("expected workspace Go mode=system, got ok=%v cfg=%+v", ok, cfg)
		}
	})

	t.Run("stack-service-remove-no-arg-removes-chosen", func(t *testing.T) {
		var buf bytes.Buffer
		// Sorted order: 1) billing, 2) order -> choose 2 ("order")
		if err := Run(t.Context(), ws, []string{"--lang=zh", "stack", "service", "remove"}, strings.NewReader("2\n"), &buf, true); err != nil {
			t.Fatalf("interactive stack service remove failed: %v\n%s", err, buf.String())
		}
		if !strings.Contains(buf.String(), "选择要移除的服务") || !strings.Contains(buf.String(), "order") {
			t.Errorf("unexpected output:\n%s", buf.String())
		}
		after, err := stack.Load(ws)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := after.Services["order"]; exists {
			t.Fatal("expected service order to be removed")
		}
		if _, exists := after.Services["billing"]; !exists {
			t.Fatal("expected service billing to remain")
		}
	})

	t.Run("stack-restart-no-arg-errors-when-workspace-empty", func(t *testing.T) {
		emptyParent := t.TempDir()
		if err := Run(t.Context(), emptyParent, []string{"stack", "init", "emptyws"}, nil, &bytes.Buffer{}, false); err != nil {
			t.Fatal(err)
		}
		emptyWS := filepath.Join(emptyParent, "emptyws")
		err := Run(t.Context(), emptyWS, []string{"--lang=zh", "stack", "restart"}, strings.NewReader("\n"), &bytes.Buffer{}, true)
		if err == nil || !strings.Contains(err.Error(), "未配置任何服务或网关") {
			t.Fatalf("expected empty-workspace restart error, got %v", err)
		}
	})
}
