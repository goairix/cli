package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack"
)

func TestWizardLanguage(t *testing.T) {
	root := t.TempDir()
	run := func(args []string, answers string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), root, args, strings.NewReader(answers), &out, true); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	args := []string{"new", "greeter", "--dry-run"}
	answers := "example.org/greeter\n\n"
	en := run(args, answers)
	zh := run(append([]string{"--lang=zh"}, args...), answers)
	for _, want := range []string{"Go 模块路径", "组件", "example.org/greeter", "http"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Chinese wizard missing %q", want)
		}
	}
	if run(append(args, "--lang=en"), answers) != en || strings.Contains(en, "Go 模块路径") {
		t.Error("language leaked into English invocation")
	}
	_, enFiles, ok1 := strings.Cut(en, "require ")
	_, zhFiles, ok2 := strings.Cut(zh, "require ")
	if !ok1 || !ok2 || enFiles != zhFiles {
		t.Fatal("changing the language changed the project preview")
	}
}

func TestStackLanguagePreservesBindings(t *testing.T) {
	var first []byte
	for _, tc := range []struct{ lang, answers, prompt string }{
		{"en", "none\nno\nyes\n\nmanaged\n1\n/team/config\n\n", "Enable remote configuration?"},
		{"zh", "none\n否\n是\n\nmanaged\n1\n/team/config\n\n", "启用远程配置"},
	} {
		root := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), root, []string{"stack", "init", "shop", "--lang=" + tc.lang}, strings.NewReader(tc.answers), &out, true); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(root, "shop", stack.ManifestFile))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.prompt) || !strings.Contains(out.String(), "/team/config") {
			t.Fatal(out.String())
		}
		if first != nil && !bytes.Equal(b, first) {
			t.Fatalf("localized wizard changed manifest:\n%s\n%s", first, b)
		}
		first = b
		if tc.lang == "zh" {
			out.Reset()
			args := []string{"stack", "service", "new", "orders", "--lang=zh", "--dry-run"}
			if err = Run(t.Context(), filepath.Join(root, "shop"), args, strings.NewReader("example.org/orders\nhttp,config-center\n否\n"), &out, true); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"Go 模块路径", "默认绑定", "自定义", "/team/config/orders", "创建并登记服务"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("binding preview missing %q: %s", want, &out)
				}
			}
		}
	}
}

func TestLanguageFlag(t *testing.T) {
	t.Setenv("GOAIRIX_LANG", "")
	for _, args := range [][]string{{"--lang"}, {"--lang=", "help"}, {"--lang=fr", "help"}} {
		if err := Run(t.Context(), t.TempDir(), args, nil, &bytes.Buffer{}, false); err == nil || !strings.Contains(err.Error(), "--lang") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"help", "--lang=zh"}, {"--lang", "zh", "help"}, {"stack", "--lang=zh", "help"}} {
		var out bytes.Buffer
		if err := Run(t.Context(), t.TempDir(), args, nil, &out, false); err != nil || !strings.Contains(out.String(), "用法") {
			t.Fatalf("%v: %s, %v", args, &out, err)
		}
	}
}

func TestLanguageEnv(t *testing.T) {
	t.Run("default_zh_from_env", func(t *testing.T) {
		t.Setenv("GOAIRIX_LANG", "zh")
		var out bytes.Buffer
		if err := Run(t.Context(), t.TempDir(), []string{"help"}, nil, &out, false); err != nil || !strings.Contains(out.String(), "用法") {
			t.Fatalf("expected Chinese help from GOAIRIX_LANG=zh: %q, %v", out.String(), err)
		}
	})
	t.Run("flag_overrides_env", func(t *testing.T) {
		t.Setenv("GOAIRIX_LANG", "zh")
		var out bytes.Buffer
		if err := Run(t.Context(), t.TempDir(), []string{"--lang=en", "help"}, nil, &out, false); err != nil || strings.Contains(out.String(), "用法") {
			t.Fatalf("expected --lang=en to override GOAIRIX_LANG: %q, %v", out.String(), err)
		}
	})
	t.Run("invalid_env", func(t *testing.T) {
		t.Setenv("GOAIRIX_LANG", "fr")
		if err := Run(t.Context(), t.TempDir(), []string{"help"}, nil, &bytes.Buffer{}, false); err == nil || !strings.Contains(err.Error(), "GOAIRIX_LANG") {
			t.Fatalf("expected GOAIRIX_LANG validation error, got %v", err)
		}
	})
}

func TestLanguageFlagLeavesLiteralArgumentsAlone(t *testing.T) {
	args := []string{"--lang=zh", "stack", "service", "new", "shop", "--dir", "--lang=en", "--", "--lang=en"}
	lang, rest, err := splitLanguage(args)
	if err != nil || lang != "zh" || !slices.Equal(rest, args[1:]) {
		t.Fatalf("lang=%q, args=%q, err=%v", lang, rest, err)
	}
}

func TestChineseCommandHelpAndErrors(t *testing.T) {
	for _, tc := range []struct {
		command, want string
		fail          bool
	}{
		{"new --help", "<模块路径>", false},
		{"new hello --help", "组件名称", false},
		{"module add hello -h", "<名称>", false},
		{"add http --help", "<组件...>", false},
		{"stack init --help", "<名称>", false},
		{"stack service new --help", "<模块路径>", false},
		{"stack service add missing --help", "服务别名", false},
		{"stack config publish hello -h", "配置文件", false},
		{"new hello --components", "选项缺少参数", true},
		{"new hello --oops", "未知选项", true},
		{"new hello --dry-run=wrong", "请输入 true 或 false", true},
		{"new hello --go-module example.org/hello --components nope", "未知组件", true},
		{"new Invalid --go-module example.org/hello --components http", "项目名", true},
		{"module add Invalid", "模块名", true},
		{"stack init Invalid", "小写", true},
		{"version", "模板 ", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			dir := t.TempDir()
			var out bytes.Buffer
			err := Run(t.Context(), dir, append([]string{"--lang=zh"}, strings.Fields(tc.command)...), nil, &out, false)
			if (err != nil) != tc.fail {
				t.Fatalf("unexpected error: %v", err)
			}
			if err != nil {
				out.WriteString(err.Error())
			}
			if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "Usage of") {
				t.Errorf("output = %q, want %q", out.String(), tc.want)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("unexpected side effects: %v %v", entries, err)
			}
		})
	}
}

func TestInitSelectsManagedGatewaySource(t *testing.T) {
	for _, tc := range []struct{ name, inputs, path, repo, branch string }{
		{"official", "\n\n", "./gateway", "", ""},
		{"project", "edge\ngit@github.com:team/edge.git\ndev\n", "edge", "git@github.com:team/edge.git", "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var out bytes.Buffer
			in := "managed\n" + tc.inputs + "\n\n\nno\nno\n\n"
			if err := Run(t.Context(), root, []string{"--lang=zh", "stack", "init", "shop"}, strings.NewReader(in), &out, true); err != nil {
				t.Fatal(err)
			}
			m, err := stack.Load(filepath.Join(root, "shop"))
			if err != nil {
				t.Fatal(err)
			}
			g := m.Gateway
			if g == nil || g.Path != tc.path || g.Repo != tc.repo || g.Branch != tc.branch || !strings.Contains(out.String(), "网关 Git 仓库") {
				t.Fatal(g, out.String())
			}
		})
	}
}
