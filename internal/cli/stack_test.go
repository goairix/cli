package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func TestStackInitStatus(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "init", "shop-dev"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "shop-dev")
	if err := Run(t.Context(), root, []string{"stack", "init", "shop-dev"}, nil, &out, false); err == nil {
		t.Fatal("existing directory accepted")
	}
	skill, err := os.ReadFile(filepath.Join(dir, ".agents/skills/goairix-cli/SKILL.md"))
	if err != nil || !bytes.Contains(skill, []byte("name: goairix-cli\n")) {
		t.Fatalf("stack skill: %v", err)
	}
	out.Reset()
	if err := Run(t.Context(), dir, []string{"stack", "status"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "shop-dev") {
		t.Fatalf("unexpected status: %s", out.String())
	}
}

func TestStackGoModulePrefix(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, override, want string
		wizard                       bool
	}{
		{"flag", "hxsyai.com/cloud/", "", "hxsyai.com/cloud/auth", false},
		{"wizard", "hxsyai.com/cloud", "", "hxsyai.com/cloud/auth", true},
		{"override", "hxsyai.com/cloud", "other.example/team/auth", "other.example/team/auth", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var out bytes.Buffer
			initArgs := []string{"stack", "init", "demo"}
			var answers string
			if tc.wizard {
				answers = "no\nno\n\n" + tc.prefix + "\n\n\n0\n"
			} else {
				initArgs = append(initArgs, "--go-module-prefix", tc.prefix)
			}
			if err := Run(t.Context(), root, initArgs, strings.NewReader(answers), &out, tc.wizard); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "demo")
			args := []string{"stack", "service", "new", "auth", "--dry-run"}
			if tc.override != "" {
				args = append(args, "--go-module", tc.override)
			}
			out.Reset()
			if err := Run(t.Context(), dir, args, strings.NewReader("\n\n"), &out, tc.wizard); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("preview missing %q: %s", tc.want, &out)
			}
		})
	}
}

func TestStackServiceNewRequiresModuleWithoutPrefix(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte("schemaVersion: 2\nname: existing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"stack", "service", "new", "auth", "--components", "http", "--dry-run"}
	err := Run(t.Context(), root, args, nil, &bytes.Buffer{}, false)
	if err == nil || !strings.Contains(err.Error(), "--go-module") {
		t.Fatalf("missing module: %v", err)
	}
}

func TestStackRejectsInvalidModulePrefixBeforeCreatingDirectory(t *testing.T) {
	for _, prefix := range []string{"/", "https://hxsyai.com/cloud", "hxsyai.com/../cloud", "hxsyai.com//cloud"} {
		root := t.TempDir()
		args := []string{"stack", "init", "demo", "--go-module-prefix", prefix}
		err := Run(t.Context(), root, args, nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "goModulePrefix") {
			t.Fatalf("prefix %q: %v", prefix, err)
		}
		if _, err := os.Stat(filepath.Join(root, "demo")); !os.IsNotExist(err) {
			t.Fatalf("invalid prefix %q created a stack: %v", prefix, err)
		}
	}
}

func TestStackInitPortableGatewayPath(t *testing.T) {
	parent := t.TempDir()
	for name, input := range map[string]string{
		"absolute": filepath.Join(parent, "absolute", "src", "edge"),
		"reenter":  "../reenter/src/edge",
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			// yes (gateway) -> path -> default listen -> default routePrefix (/v1) -> no (etcd) -> empty middlewares -> empty prefix -> empty goproxy -> empty goVersion -> stack Go
			answers := "yes\n" + input + "\n\n\nno\n\n\n\n\n0\n"
			if err := Run(t.Context(), parent, []string{"stack", "init", name}, strings.NewReader(answers), &out, true); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, name)
			m, err := stack.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if m.Gateway == nil || m.Gateway.Path != "src/edge" || m.Gateway.RoutePrefix != "/v1" {
				t.Errorf("gateway = %+v, want path src/edge routePrefix /v1", m.Gateway)
			}
			ignore, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
			if err != nil || !strings.Contains(string(ignore), "\n/src/edge/\n") {
				t.Fatalf("missing checkout ignore rule: %q, %v", ignore, err)
			}
		})
	}
}

func TestStackInitWizardSetsGatewayConfigMode(t *testing.T) {
	for _, tc := range []struct {
		name, answer, want string
	}{
		{"default-etcd", "", "etcd"},
		{"explicit-local", "local", "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			var out bytes.Buffer
			// gateway: yes -> default path -> default listen -> default routePrefix (/v1)
			// etcd: yes -> ui: no
			// gateway discovery: registry -> configMode: tc.answer -> middlewares: empty -> prefix: empty -> goproxy: empty -> goVersion: empty -> stack Go
			answers := "yes\n\n\n\nyes\nno\nregistry\n" + tc.answer + "\n\n\n\n\n0\n"
			if err := Run(t.Context(), parent, []string{"stack", "init", "shop"}, strings.NewReader(answers), &out, true); err != nil {
				t.Fatal(err)
			}
			m, err := stack.Load(filepath.Join(parent, "shop"))
			if err != nil {
				t.Fatal(err)
			}
			if m.Gateway == nil || m.Gateway.Discovery != "registry" || m.Gateway.ConfigMode != tc.want {
				t.Fatalf("gateway = %+v, want discovery=registry configMode=%s", m.Gateway, tc.want)
			}
		})
	}
}

func TestStackInitGoProxyFlagAndWizard(t *testing.T) {
	const gp = "https://goproxy.cn,direct"
	t.Run("flag", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--go-proxy", gp}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		m, err := stack.Load(filepath.Join(parent, "shop"))
		if err != nil || m.GoProxy != gp {
			t.Fatalf("goProxy = %q, err = %v", m.GoProxy, err)
		}
	})
	t.Run("wizard", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		// gateway: no -> etcd: no -> middlewares: empty -> prefix: empty -> goproxy: gp -> goVersion: empty -> stack Go
		answers := "no\nno\n\n\n" + gp + "\n\n0\n"
		if err := Run(t.Context(), parent, []string{"stack", "init", "shop"}, strings.NewReader(answers), &out, true); err != nil {
			t.Fatal(err)
		}
		m, err := stack.Load(filepath.Join(parent, "shop"))
		if err != nil || m.GoProxy != gp {
			t.Fatalf("goProxy = %q, err = %v", m.GoProxy, err)
		}
	})
	t.Run("invalid-flag-no-dir", func(t *testing.T) {
		parent := t.TempDir()
		if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--go-proxy", "ftp://bad"}, nil, &bytes.Buffer{}, false); err == nil {
			t.Fatal("expected error for invalid --go-proxy")
		}
		if _, err := os.Stat(filepath.Join(parent, "shop")); !os.IsNotExist(err) {
			t.Fatalf("invalid --go-proxy created directory: %v", err)
		}
	})
}

const bindingStackManifest = `schemaVersion: 2
name: shop
infra:
  etcd:
    enabled: true
    keyPrefix: /team
gateway:
  enabled: true
  listen: 127.0.0.1:8080
  discovery: registry
`

func TestStackServiceNewBindingPreview(t *testing.T) {
	for _, tc := range []struct {
		name, components, answers, want string
		tty                             bool
	}{
		{"script", "gateway,config-center,grpc-server,registry", "", "/team/config/orders.yaml", false},
		{"accept", "gateway,config-center", "\n", "Gateway route: /api/orders -> orders", true},
		{"http-only", "http", "", "Configuration: local file\n  Gateway route: off", false},
		{"opt-out", "gateway,config-center", "yes\nno\nno\n\n", "Selected bindings for orders (app.name: orders)\n  Configuration: local file\n  Gateway route: off", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "shop")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(root, stack.ManifestFile)
			if err := os.WriteFile(manifest, []byte(bindingStackManifest), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			args := []string{"stack", "service", "new", "orders", "--go-module", "example.org/orders", "--components", tc.components, "--dry-run"}
			if err := Run(t.Context(), root, args, strings.NewReader(tc.answers), &out, tc.tty); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("missing %q in %s", tc.want, out.String())
			}
			if b, err := os.ReadFile(manifest); err != nil || string(b) != bindingStackManifest {
				t.Fatal("preview wrote manifest")
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
				t.Fatal("preview created stack state")
			}
		})
	}
}

func TestStackServiceAddRemoveAndEnv(t *testing.T) {
	const manifest = bindingStackManifest
	service := moduleFixture(t, "http", "gateway", "config-center", "grpc-server", "registry")
	for name, data := range map[string]string{
		"configs/config.yaml": "app: {name: deployed-name}\nserver: {http: {enabled: true, port: 8081}, grpc: {enabled: true, port: 8082}}\n",
		"api/go.mod":          "module example.org/projects/sample/v2/api\n",
	} {
		path := filepath.Join(service, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, stack.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), dir, []string{"stack", "service", "add", service, "--as", "orders"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	m, err := stack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := m.Services["orders"]
	if s.ConfigMode != "etcd" || s.Route == nil || s.Route.Prefix != "/api/orders" || !s.Route.StripPrefix {
		t.Fatalf("unexpected inherited bindings: %+v", s)
	}

	// Verify stack env outputs JSON cleanly for IDE debugging.
	out.Reset()
	if err := Run(t.Context(), dir, []string{"stack", "env", "orders", "--format", "json"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	var envInfo stack.ServiceEnv
	if err := json.Unmarshal(out.Bytes(), &envInfo); err != nil {
		t.Fatalf("invalid env json: %v\n%s", err, out.String())
	}
	if envInfo.Alias != "orders" || envInfo.Ports.HTTP == 0 || envInfo.Ports.GRPC == 0 {
		t.Fatalf("unexpected ServiceEnv: %+v", envInfo)
	}

	// Verify stack service remove deletes manifest entry while keeping source directory (and formats ZH cleanly).
	out.Reset()
	if err := Run(t.Context(), dir, []string{"stack", "service", "remove", "orders", "--lang=zh"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "已将服务 orders 从 goairix.stack.yaml 移除") {
		t.Fatalf("unexpected zh remove message: %q", out.String())
	}
	m, err = stack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Services["orders"]; ok {
		t.Fatalf("service orders was not removed: %+v", m.Services)
	}
}

func TestStackServiceCheckoutFlags(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(root, stack.ManifestFile)
	const initial = "schemaVersion: 2\nname: dao\n"
	if err := os.WriteFile(manifest, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	service := filepath.Join(root, "sample")
	if err := os.CopyFS(service, os.DirFS(moduleFixture(t, "http"))); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(service, "configs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(service, "configs/config.yaml"), []byte("app: {name: sample}\nserver: {http: {enabled: true, port: 8080}}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const repo = "git@example.org:team/passport.git"
	options := []string{"--repo", repo, "--branch", "dev", "--lang=zh"}
	var out bytes.Buffer
	for _, cmd := range [][]string{
		{"stack", "service", "new", "passport", "--go-module", "example.com/passport", "--components", "http"},
		{"stack", "service", "add", service},
	} {
		out.Reset()
		args := append(append(cmd, options...), "--dry-run")
		if err := Run(t.Context(), root, args, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "缺失时克隆") || !strings.Contains(out.String(), repo) {
			t.Fatal(out.String())
		}
	}
	if got, _ := os.ReadFile(manifest); string(got) != initial {
		t.Fatal("preview changed manifest")
	}
	if err := Run(t.Context(), root, append([]string{"stack", "service", "add", service}, options...), nil, &out, false); err != nil {
		t.Fatal(err)
	}
	if ignore, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || !strings.Contains(string(ignore), "/sample/") {
		t.Fatalf("registered source directory missing from stack .gitignore: %s, %v", ignore, err)
	}
	m, err := stack.Load(root)
	if err != nil || m.Services["sample"].Repo != repo || m.Services["sample"].Branch != "dev" {
		t.Fatal(m.Services, err)
	}
}

func TestStackRestartUsage(t *testing.T) {
	for _, args := range [][]string{{"stack", "restart"}, {"stack", "restart", "one", "two"}} {
		err := Run(t.Context(), t.TempDir(), args, nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "stack restart <alias|gateway>") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	var out bytes.Buffer
	if err := Run(t.Context(), t.TempDir(), []string{"stack", "restart", "--help", "--lang=zh"}, nil, &out, false); err != nil || !strings.Contains(out.String(), "服务别名") {
		t.Fatalf("%s: %v", out.String(), err)
	}
}

func TestSelectStackGo(t *testing.T) {
	installed := []stack.LocalSDK{{Version: "go1.26.11", Root: "/first"}, {Version: "go1.27.4", Root: "/newer"}}
	// Default prefers local SDK (1) when stack .go/ is not yet cached; explicit 0 still selects .go/.
	for _, tc := range []struct{ input, want string }{{"\n", "/first"}, {"1\n", "/first"}, {"9\n2\n", "/newer"}, {"0\n", ""}} {
		var out bytes.Buffer
		p := &stackPrompts{lang: "zh", read: newPromptReader(t.Context(), "zh", strings.NewReader(tc.input), &out), output: &out}
		got, err := p.selectGo(installed)
		if err != nil || got != tc.want || !strings.Contains(out.String(), "go1.27.4") || !strings.Contains(out.String(), ".go/") {
			t.Fatalf("input %q: got %q, %v; output %s", tc.input, got, err, out.String())
		}
	}
	// When stack .go/ is already cached, empty input defaults to 0 (.go/).
	var out bytes.Buffer
	p := &stackPrompts{lang: "zh", read: newPromptReader(t.Context(), "zh", strings.NewReader("\n"), &out), output: &out}
	if got, err := p.selectGoWithDefault(installed, true); err != nil || got != "" {
		t.Fatalf("preferPrivate default: got %q, %v", got, err)
	}
}

func TestAskProxy(t *testing.T) {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(key, "")
	}
	directOK := func(context.Context, string) bool { return true }
	directFail := func(context.Context, string) bool { return false }
	noDetect := func(context.Context, string) string { return "" }
	found7897 := func(context.Context, string) string { return "http://127.0.0.1:7897" }

	t.Run("direct-succeeds-silently", func(t *testing.T) {
		detectCalled := false
		var out bytes.Buffer
		p := &stackPrompts{
			ctx:         t.Context(),
			lang:        "zh",
			read:        newPromptReader(t.Context(), "zh", strings.NewReader(""), &out),
			output:      &out,
			probeDirect: directOK,
			detectProxy: func(context.Context, string) string { detectCalled = true; return "http://127.0.0.1:7890" },
		}
		got, err := p.askProxy("https://dl.google.com/go/")
		if err != nil || got != "" || detectCalled || out.Len() != 0 {
			t.Fatalf("got (%q, %v) detectCalled=%v out=%q", got, err, detectCalled, out.String())
		}
	})
	t.Run("direct-fails-auto-uses-7897", func(t *testing.T) {
		var out bytes.Buffer
		p := &stackPrompts{
			ctx:         t.Context(),
			lang:        "zh",
			read:        newPromptReader(t.Context(), "zh", strings.NewReader(""), &out),
			output:      &out,
			probeDirect: directFail,
			detectProxy: found7897,
		}
		got, err := p.askProxy("https://dl.google.com/go/")
		if err != nil || got != "http://127.0.0.1:7897" {
			t.Fatalf("got (%q, %v), out=%s", got, err, out.String())
		}
		if !strings.Contains(out.String(), "自动使用本地代理：http://127.0.0.1:7897") {
			t.Fatalf("missing auto-proxy message: %s", out.String())
		}
	})
	t.Run("fallback-manual-prompt-and-retry", func(t *testing.T) {
		var out bytes.Buffer
		p := &stackPrompts{
			ctx:         t.Context(),
			lang:        "zh",
			read:        newPromptReader(t.Context(), "zh", strings.NewReader("ftp://bad\nsocks5://127.0.0.1:1080\n"), &out),
			output:      &out,
			probeDirect: directFail,
			detectProxy: noDetect,
		}
		got, err := p.askProxy("https://dl.google.com/go/")
		if err != nil || got != "socks5://127.0.0.1:1080" {
			t.Fatalf("got (%q, %v), out=%s", got, err, out.String())
		}
		if !strings.Contains(out.String(), "未检测到可用的本地代理（7890/7897）") || !strings.Contains(out.String(), "不支持的代理协议") {
			t.Fatalf("unexpected output: %s", out.String())
		}
	})
	t.Run("fallback-empty-declines-subsequent-prompts", func(t *testing.T) {
		var out bytes.Buffer
		p := &stackPrompts{
			ctx:         t.Context(),
			lang:        "en",
			read:        newPromptReader(t.Context(), "en", strings.NewReader("\n"), &out),
			output:      &out,
			probeDirect: directFail,
			detectProxy: noDetect,
		}
		got, err := p.askProxy("https://dl.google.com/go/")
		if err != nil || got != "" {
			t.Fatalf("first call: got (%q, %v)", got, err)
		}
		// Second call does not prompt again after user left empty.
		got, err = p.askProxy("https://github.com")
		if err != nil || got != "" {
			t.Fatalf("second call: got (%q, %v)", got, err)
		}
	})
	t.Run("multi-host-direct-then-proxy", func(t *testing.T) {
		var out bytes.Buffer
		p := &stackPrompts{
			ctx:    t.Context(),
			lang:   "en",
			read:   newPromptReader(t.Context(), "en", strings.NewReader(""), &out),
			output: &out,
			probeDirect: func(_ context.Context, probeURL string) bool {
				return strings.Contains(probeURL, "git.internal")
			},
			detectProxy: found7897,
		}
		got, err := p.askProxy("http://git.internal")
		if err != nil || got != "" {
			t.Fatalf("internal host: got (%q, %v)", got, err)
		}
		got, err = p.askProxy("https://github.com")
		if err != nil || got != "http://127.0.0.1:7897" {
			t.Fatalf("github host: got (%q, %v)", got, err)
		}
	})
}

func TestInteractivePromptsRetryInvalidInputs(t *testing.T) {
	t.Run("service-new-invalid-route-prefix-recovers", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "shop")
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte(bindingStackManifest), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		// customize: yes -> sync etcd: yes -> expose route: yes -> route prefix: "yes" (invalid!) -> "" (accept default /api/passport) -> strip: yes -> envFile: "../bad" (invalid!) -> "" (empty)
		answers := "yes\nyes\nyes\nyes\n\nyes\n../bad\n\n"
		args := []string{"stack", "service", "new", "passport", "--lang=zh", "--go-module", "example.org/passport", "--components", "gateway,config-center", "--dry-run"}
		if err := Run(t.Context(), root, args, strings.NewReader(answers), &out, true); err != nil {
			t.Fatalf("expected recovery on invalid route/envFile, got err=%v\nout=%s", err, out.String())
		}
		for _, want := range []string{"必须以 / 开头", "相对路径", "/api/passport -> passport"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("missing %q in output:\n%s", want, out.String())
			}
		}
	})

	t.Run("stack-init-invalid-fields-recover", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		// gateway: maybe (invalid) -> yes -> path: default -> listen: bad (invalid) -> 127.0.0.1:8080 -> routePrefix: bad (invalid) -> /v2
		// etcd: yes -> ui: no
		// discovery: nope (invalid) -> registry -> configMode: nope (invalid) -> etcd
		// middlewares: badmw (invalid) -> postgres,redis -> customize: no -> prefix: "" -> goproxy: ftp://bad (invalid) -> https://goproxy.cn,direct
		// goVersion: 1.25.0 (invalid) -> 1.26.12 -> selectGo: 0 (stack .go/)
		answers := "maybe\nyes\n\nbad\n127.0.0.1:8080\nbad\n/v2\nyes\nno\nnope\nregistry\nnope\netcd\nbadmw\npostgres,redis\nno\n\nftp://bad\nhttps://goproxy.cn,direct\n1.25.0\n1.26.12\n0\n"
		if err := Run(t.Context(), parent, []string{"stack", "init", "shop", "--lang=zh"}, strings.NewReader(answers), &out, true); err != nil {
			t.Fatalf("expected recovery in stack init, got err=%v\nout=%s", err, out.String())
		}
		m, err := stack.Load(filepath.Join(parent, "shop"))
		if err != nil {
			t.Fatal(err)
		}
		if m.Gateway == nil || m.Gateway.Listen != "127.0.0.1:8080" || m.Gateway.RoutePrefix != "/v2" || m.Gateway.Discovery != "registry" || m.Gateway.ConfigMode != "etcd" || m.GoProxy != "https://goproxy.cn,direct" || m.GoVersion != "1.26.12" || !m.PostgresLocal() || !m.RedisLocal() {
			t.Fatalf("unexpected manifest: %+v", m)
		}
		if !stack.HasConfiguredWorkspaceGo(filepath.Join(parent, "shop")) {
			t.Fatalf("expected interactive stack init to persist workspace Go selection")
		}
	})

	t.Run("stack-init-customize-middlewares", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		// gateway: no -> etcd: no -> middlewares: postgres,redis,rabbitmq -> customize: yes
		// postgres: local (no), custom image, invalid port 99999 -> 15432, user dev, pass devpw, shared DB shared_app
		// redis: external (yes), host 10.0.0.8, port 6379, pass rpw
		// rabbitmq: local (no), default image, port 15672, uiPort 25672, user rmq, pass mqpw, vhost /dev
		// prefix: "", goproxy: "", goVersion: "", selectGo: 0 (stack .go/)
		answers := strings.Join([]string{
			"no", "no", "postgres,redis,rabbitmq", "yes",
			"no", "mirror.example.com/postgres:17", "99999", "15432", "dev", "devpw", "shared_app",
			"yes", "10.0.0.8", "6379", "rpw",
			"no", "", "15672", "25672", "rmq", "mqpw", "/dev",
			"", "", "", "0",
		}, "\n") + "\n"
		if err := Run(t.Context(), parent, []string{"stack", "init", "custom", "--lang=zh"}, strings.NewReader(answers), &out, true); err != nil {
			t.Fatalf("customize middlewares failed: %v\nout=%s", err, out.String())
		}
		m, err := stack.Load(filepath.Join(parent, "custom"))
		if err != nil {
			t.Fatal(err)
		}
		if m.Infra == nil || m.Infra.Postgres == nil || m.Infra.Postgres.External || m.Infra.Postgres.Image != "mirror.example.com/postgres:17" || m.Infra.Postgres.Port != 15432 || m.Infra.Postgres.Username != "dev" || m.Infra.Postgres.Password != "devpw" || m.Infra.Postgres.Database != "shared_app" {
			t.Fatalf("unexpected postgres: %+v", m.Infra.Postgres)
		}
		if m.Infra.Redis == nil || !m.Infra.Redis.External || m.Infra.Redis.Host != "10.0.0.8" || m.Infra.Redis.Port != 6379 || m.Infra.Redis.Password != "rpw" {
			t.Fatalf("unexpected redis: %+v", m.Infra.Redis)
		}
		if m.Infra.RabbitMQ == nil || m.Infra.RabbitMQ.External || m.Infra.RabbitMQ.Port != 15672 || m.Infra.RabbitMQ.UIPort != 25672 || m.Infra.RabbitMQ.Username != "rmq" || m.Infra.RabbitMQ.Password != "mqpw" || m.Infra.RabbitMQ.VHost != "/dev" {
			t.Fatalf("unexpected rabbitmq: %+v", m.Infra.RabbitMQ)
		}
	})

	t.Run("stack-init-infra-flag", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "agent", "--infra", "etcd,postgres,redis,rabbitmq", "--database", "agent_shared"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		m, err := stack.Load(filepath.Join(parent, "agent"))
		if err != nil {
			t.Fatal(err)
		}
		if !m.EtcdEnabled() || !m.PostgresLocal() || !m.RedisLocal() || !m.RabbitMQLocal() || m.MySQLEnabled() || m.MinIOEnabled() {
			t.Fatalf("unexpected infra from --infra flag: %+v", m.Infra)
		}
		if m.Infra.Postgres.Database != "agent_shared" {
			t.Fatalf("expected shared postgres database agent_shared, got %+v", m.Infra.Postgres)
		}
		// Reject --database when no SQL infra is enabled.
		if err := Run(t.Context(), parent, []string{"stack", "init", "nosql", "--infra", "redis", "--database", "oops"}, nil, &out, false); err == nil {
			t.Fatal("expected --database without postgres/mysql to fail")
		}
	})

	t.Run("stack-service-add-database-flag", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "mall", "--infra", "postgres"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		ws := filepath.Join(parent, "mall")
		pack, err := scaffold.EmbeddedPack()
		if err != nil {
			t.Fatal(err)
		}
		mkSvc := func(name string, comps []string) {
			t.Helper()
			p, err := scaffold.NewProject(pack, name, "example.com/mall/"+name, comps)
			if err != nil {
				t.Fatal(err)
			}
			files, err := pack.Render(p)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(ws, name)
			for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, f), files[f].Data, 0644); err != nil {
					t.Fatal(err)
				}
			}
		}
		mkSvc("order", []string{"http", "database"})
		mkSvc("ping", []string{"http"})

		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "service", "add", "order", "--database", "mall_shared"}, nil, &out, false); err != nil {
			t.Fatalf("service add --database failed: %v\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "Database: postgres / mall_shared (service override)") {
			t.Fatalf("expected database summary in bindings output:\n%s", out.String())
		}
		m, err := stack.Load(ws)
		if err != nil {
			t.Fatal(err)
		}
		if m.Services["order"].Database != "mall_shared" {
			t.Fatalf("expected services.order.database = mall_shared, got %+v", m.Services["order"])
		}
		// Reject --database on service without database component.
		if err := Run(t.Context(), ws, []string{"stack", "service", "add", "ping", "--database", "mall_shared"}, nil, &out, false); err == nil {
			t.Fatal("expected --database to fail on service without database component")
		}
	})

	t.Run("stack-go-management-and-init-flags", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		// Reject goVersion below minimum.
		if err := Run(t.Context(), parent, []string{"stack", "init", "oldgo", "--go-version", "1.25.0"}, nil, &out, false); err == nil {
			t.Fatal("expected --go-version 1.25.0 to fail")
		}
		// Valid --go-version and --go stack.
		if err := Run(t.Context(), parent, []string{"stack", "init", "gows", "--go-version", "go1.26.11", "--go", "stack"}, nil, &out, false); err != nil {
			t.Fatalf("stack init --go-version --go failed: %v\n%s", err, out.String())
		}
		ws := filepath.Join(parent, "gows")
		m, err := stack.Load(ws)
		if err != nil {
			t.Fatal(err)
		}
		if m.GoVersion != "1.26.11" {
			t.Fatalf("manifest goVersion = %q, want 1.26.11", m.GoVersion)
		}
		if !stack.HasConfiguredWorkspaceGo(ws) {
			t.Fatal("expected workspace Go config to be saved during stack init --go stack")
		}

		// stack go status --json
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "go", "status", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack go status --json: %v\n%s", err, out.String())
		}
		var statusRep stack.GoStatusReport
		if err := json.Unmarshal(out.Bytes(), &statusRep); err != nil {
			t.Fatalf("invalid go status JSON: %v\n%s", err, out.String())
		}
		if statusRep.TargetVersion != "go1.26.11" || statusRep.Mode != stack.GoModeStack {
			t.Fatalf("unexpected go status: %+v", statusRep)
		}

		// stack go list --json
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "go", "list", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack go list --json: %v\n%s", err, out.String())
		}
		var listRep stack.GoListReport
		if err := json.Unmarshal(out.Bytes(), &listRep); err != nil {
			t.Fatalf("invalid go list JSON: %v\n%s", err, out.String())
		}
		if listRep.TargetVersion != "go1.26.11" {
			t.Fatalf("unexpected go list: %+v", listRep)
		}

		// stack go use <local SDK> (reuse current Go SDK running tests)
		if len(listRep.LocalSDKs) > 0 {
			sdkRoot := listRep.LocalSDKs[0].Root
			out.Reset()
			if err := Run(t.Context(), ws, []string{"stack", "go", "use", sdkRoot}, nil, &out, false); err != nil {
				t.Fatalf("stack go use %s: %v\n%s", sdkRoot, err, out.String())
			}
			out.Reset()
			if err := Run(t.Context(), ws, []string{"stack", "go", "env", "--format", "json"}, nil, &out, false); err != nil {
				t.Fatalf("stack go env --format json: %v\n%s", err, out.String())
			}
			var envRep stack.GoEnvReport
			if err := json.Unmarshal(out.Bytes(), &envRep); err != nil {
				t.Fatalf("invalid go env JSON: %v\n%s", err, out.String())
			}
			if envRep.GoRoot != sdkRoot || envRep.GoToolchain != "local" {
				t.Fatalf("unexpected go env: %+v", envRep)
			}
		}

		// stack go use system
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "go", "use", "system"}, nil, &out, false); err != nil {
			t.Fatalf("stack go use system: %v\n%s", err, out.String())
		}
		cfg, ok, err := stack.LoadWorkspaceGoConfig(ws)
		if err != nil || !ok || cfg.Mode != stack.GoModeSystem {
			t.Fatalf("expected system mode in go.json, got %+v ok=%v err=%v", cfg, ok, err)
		}

		// stack go clean (no-op on empty .go/)
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "go", "clean"}, nil, &out, false); err != nil {
			t.Fatalf("stack go clean: %v\n%s", err, out.String())
		}
	})

	t.Run("stack-sync-fresh-clone-and-goversion-bump", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "cloned", "--go-version", "1.26.11"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		ws := filepath.Join(parent, "cloned")
		// Add a minimal service checkout with no .goairix/go.json and no .goairix.local.mk (simulating fresh git clone).
		pack, err := scaffold.EmbeddedPack()
		if err != nil {
			t.Fatal(err)
		}
		p, err := scaffold.NewProject(pack, "orders", "example.com/cloned/orders", []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		svcDir := filepath.Join(ws, "orders")
		for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(svcDir, f)), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(svcDir, f), files[f].Data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := Run(t.Context(), ws, []string{"stack", "service", "add", "orders"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}

		// Fresh clone has no .goairix/go.json yet.
		if stack.HasConfiguredWorkspaceGo(ws) {
			t.Fatal("fresh clone should not have .goairix/go.json yet")
		}

		// Running `stack sync` aligns Go SDK, persists .goairix/go.json, and writes orders/.goairix.local.mk.
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "sync"}, nil, &out, false); err != nil {
			t.Fatalf("stack sync failed: %v\n%s", err, out.String())
		}
		if !stack.HasConfiguredWorkspaceGo(ws) {
			t.Fatal("expected stack sync to persist workspace Go config")
		}
		if _, err := os.Stat(filepath.Join(svcDir, ".goairix.local.mk")); err != nil {
			t.Fatalf("expected stack sync to write orders/.goairix.local.mk: %v", err)
		}

		// Simulate `git pull` bumping goVersion in goairix.stack.yaml above the configured local SDK.
		raw, err := os.ReadFile(filepath.Join(ws, stack.ManifestFile))
		if err != nil {
			t.Fatal(err)
		}
		bumped := strings.Replace(string(raw), "1.26.11", "1.99.0", 1)
		if err := os.WriteFile(filepath.Join(ws, stack.ManifestFile), []byte(bumped), 0644); err != nil {
			t.Fatal(err)
		}
		if stack.HasConfiguredWorkspaceGo(ws) {
			t.Fatal("outdated local Go binding must not be treated as configured after goVersion bump")
		}
		goStatus, err := stack.CollectWorkspaceGoStatus(t.Context(), ws)
		if err != nil {
			t.Fatal(err)
		}
		if goStatus.Ready || !strings.Contains(goStatus.Warning, "go1.99.0") {
			t.Fatalf("expected not-ready status with go1.99.0 warning, got: %+v", goStatus)
		}
		// stack go env must refuse to export an outdated SDK when goVersion was bumped.
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "go", "env"}, nil, &out, false); err == nil {
			t.Fatalf("expected stack go env to fail when local SDK is outdated, got output:\n%s", out.String())
		}
	})

	t.Run("stack-init-go-flag-revalidated-after-interactive-goversion", func(t *testing.T) {
		parent := t.TempDir()
		sdks := stack.DiscoverLocalGo(t.Context(), "", "")
		if len(sdks) == 0 {
			t.Skip("no local Go SDK discovered")
		}
		// User passes --go <local go1.26.x> without --go-version, then enters 1.99.0 interactively.
		// Final validation must reject the mismatch instead of writing an incompatible go.json.
		answers := strings.Join([]string{
			"no",     // gateway
			"no",     // etcd
			"",       // middlewares
			"",       // go module prefix
			"",       // go proxy
			"1.99.0", // goVersion above the --go local SDK
		}, "\n") + "\n"
		var out bytes.Buffer
		err := Run(t.Context(), parent, []string{"stack", "init", "mismatch", "--go", sdks[0].Root}, strings.NewReader(answers), &out, true)
		if err == nil || !strings.Contains(err.Error(), "go1.99.0") {
			t.Fatalf("expected mismatch error for interactive goVersion 1.99.0 vs --go %s, got err=%v\nout=%s", sdks[0].Root, err, out.String())
		}
		if _, statErr := os.Stat(filepath.Join(parent, "mismatch")); !os.IsNotExist(statErr) {
			t.Fatalf("workspace directory should not be created when --go fails final validation")
		}
	})

	t.Run("stack-gateway-add-and-remove", func(t *testing.T) {
		parent := t.TempDir()
		var out bytes.Buffer
		if err := Run(t.Context(), parent, []string{"stack", "init", "gwops", "--infra", "etcd"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		ws := filepath.Join(parent, "gwops")

		// Non-interactive `stack gateway add` defaults to routePrefix=/v1, discovery=registry, configMode=etcd.
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "gateway", "add"}, nil, &out, false); err != nil {
			t.Fatalf("stack gateway add failed: %v\n%s", err, out.String())
		}
		m, err := stack.Load(ws)
		if err != nil {
			t.Fatal(err)
		}
		if m.Gateway == nil || !m.Gateway.Enabled || m.Gateway.RoutePrefix != "/v1" || m.Gateway.Discovery != "registry" || m.Gateway.ConfigMode != "etcd" {
			t.Fatalf("unexpected gateway after add: %+v", m.Gateway)
		}
		// Duplicate add must fail cleanly.
		if err := Run(t.Context(), ws, []string{"stack", "gateway", "add"}, nil, &out, false); err == nil {
			t.Fatal("expected duplicate stack gateway add to fail")
		}

		// Remove gateway.
		out.Reset()
		if err := Run(t.Context(), ws, []string{"stack", "gateway", "remove"}, nil, &out, false); err != nil {
			t.Fatalf("stack gateway remove failed: %v\n%s", err, out.String())
		}
		m, err = stack.Load(ws)
		if err != nil || m.GatewayEnabled() {
			t.Fatalf("expected gateway removed, got %+v err=%v", m.Gateway, err)
		}

		// Interactive add with '-' clears routePrefix.
		out.Reset()
		answers := "\n127.0.0.1:9080\n-\nstatic\nlocal\n"
		if err := Run(t.Context(), ws, []string{"stack", "gateway", "add", "--lang=zh"}, strings.NewReader(answers), &out, true); err != nil {
			t.Fatalf("interactive stack gateway add failed: %v\n%s", err, out.String())
		}
		m, err = stack.Load(ws)
		if err != nil {
			t.Fatal(err)
		}
		if m.Gateway == nil || m.Gateway.Listen != "127.0.0.1:9080" || m.Gateway.RoutePrefix != "" || m.Gateway.Discovery != "static" || m.Gateway.ConfigMode != "local" {
			t.Fatalf("unexpected gateway after interactive add: %+v", m.Gateway)
		}
	})
}
