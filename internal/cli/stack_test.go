package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack"
)

func TestStackInitPlan(t *testing.T) {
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
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for i := 0; i < 2; i++ {
		out.Reset()
		if err := Run(t.Context(), dir, []string{"stack", "plan"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "shop-dev") || i > 0 && previous != out.String() {
			t.Fatalf("unstable plan: %s", out.String())
		}
		previous = out.String()
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(before) {
		t.Fatalf("offline plan wrote files: %v %v", entries, err)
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
				answers = "none\nno\nno\n" + tc.prefix + "\n"
			} else {
				initArgs = append(initArgs, "--go-module-prefix", tc.prefix)
			}
			if err := Run(t.Context(), root, initArgs, strings.NewReader(answers), &out, tc.wizard); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "demo")
			args := []string{"stack", "service", "new", "auth", "--components", "http", "--dry-run"}
			if tc.override != "" {
				args = append(args, "--go-module", tc.override)
			}
			out.Reset()
			if err := Run(t.Context(), dir, args, strings.NewReader("\n"), &out, tc.wizard); err != nil {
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
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte("schemaVersion: 1\nname: existing\n"), 0600); err != nil {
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

func TestStackInitGatewayConfigurationSource(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		answers []string
		want    string
	}{
		{"managed", []string{"managed", "", "", "", "etcd", "", "", "1", "", "", "no", "no"}, "/shop/config/gateway.yaml"},
		{"external", []string{"external", "https://edge.example", "file", "local/gateway.yaml", "static", "no", "no"}, "local/gateway.yaml"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := t.TempDir()
			var out bytes.Buffer
			args := []string{"--lang=zh", "stack", "init", "shop"}
			if err := Run(t.Context(), root, args, strings.NewReader(strings.Join(tc.answers, "\n")+"\n\n"), &out, true); err != nil {
				t.Fatal(err)
			}
			manifest, err := os.ReadFile(filepath.Join(root, "shop", stack.ManifestFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "完整网关配置") || !bytes.Contains(manifest, []byte("configFrom:")) || !bytes.Contains(manifest, []byte(tc.want)) {
				t.Fatalf("%s\n%s", out.String(), manifest)
			}
		})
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
			answers := "managed\n" + input + "\n\n\n\n\nno\nno\n\n"
			if err := Run(t.Context(), parent, []string{"stack", "init", name}, strings.NewReader(answers), &out, true); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, name)
			m, err := stack.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if m.Gateway.Path != "src/edge" {
				t.Errorf("gateway.path = %q, want src/edge", m.Gateway.Path)
			}
			ignore, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
			if err != nil || !strings.Contains(string(ignore), "\n/src/edge/\n") {
				t.Fatalf("missing checkout ignore rule: %q, %v", ignore, err)
			}
			moved := filepath.Join(parent, name+"-moved")
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			if err := Run(t.Context(), moved, []string{"stack", "plan"}, nil, &out, false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), filepath.Join(moved, "src", "edge")+" during up") {
				t.Fatalf("plan did not schedule the relocated gateway checkout: %s", &out)
			}
		})
	}
}

func TestStackServiceInteractiveDryRun(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "init", "shop"}, nil, &out, false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "shop")
	cmd := []string{"stack", "service", "new", "greeting", "--go-module", "example.com/greeting", "--components", "http", "--dry-run"}
	err := Run(t.Context(), dir, cmd, strings.NewReader("yes\n127.0.0.1:8081\n\n\n"), &out, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "HTTP: host 127.0.0.1:8081 -> container port") {
		t.Fatalf("preview omitted the explicit host mapping: %s", &out)
	}
	if !strings.Contains(out.String(), filepath.Join(dir, "greeting")) {
		t.Fatalf("preview omitted the stack-local destination: %s", out.String())
	}
	if _, err = os.Stat(filepath.Join(dir, "greeting")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote service")
	}
	out.Reset()
	err = Run(t.Context(), dir, cmd, strings.NewReader("yes\ninvalid-address\n\n\n"), &out, true)
	if err == nil {
		t.Fatal("accepted invalid published listener")
	}
}

const bindingStackManifest = `schemaVersion: 1
name: shop
backends:
  cluster: {driver: etcd, mode: managed, members: 1}
configCenter: {backend: cluster, keyPrefix: /team/config/}
registry:
  http: {backend: cluster, prefix: /team/http}
  grpc: {backend: cluster, prefix: /team/grpc}
gateway:
  mode: managed
  listen: 127.0.0.1:8080
  routesFrom: {type: etcd, backend: cluster, key: /team/gateway/routes}
  discovery: registry
`

func TestStackServiceNewBindingPreview(t *testing.T) {
	for _, tc := range []struct {
		name, components, answers, want string
		tty                             bool
	}{
		{"script", "gateway,config-center,grpc-server,registry", "", "gRPC registry: cluster, prefix /team/grpc", false},
		{"accept", "gateway,config-center", "\n", "registry route /api/orders -> orders", true},
		{"http-only", "http", "", "Configuration: local\n  Gateway: off", false},
		{"opt-out", "gateway,config-center", "yes\nno\n\nno\n\n", "Selected bindings for orders (app.name: orders)\n  Configuration: local\n  Gateway: off", true},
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
			if !strings.Contains(out.String(), "no host port published") {
				t.Fatalf("default host port visibility missing: %s", &out)
			}
			if tc.name == "script" && (!strings.Contains(out.String(), "/team/config/orders") || !strings.Contains(out.String(), "/team/gateway/routes")) {
				t.Fatal(out.String())
			}
			if b, err := os.ReadFile(manifest); err != nil || string(b) != bindingStackManifest {
				t.Fatal("preview wrote manifest")
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
				t.Fatal("preview created stack state")
			}
			if _, err := os.Stat(filepath.Join(base, "orders")); !os.IsNotExist(err) {
				t.Fatal("preview created service")
			}
		})
	}
}

func TestStackServiceAddInheritsExistingStack(t *testing.T) {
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
	for _, tc := range []struct {
		name, alias, answers string
		key, route           string
		tty, disable         bool
	}{
		{name: "script", alias: "orders"},
		{name: "accept", tty: true, answers: "\n"},
		{name: "overrides", alias: "orders", tty: true, answers: "yes\nyes\n/team/config/manual\n\nyes\n/custom/orders\nno\nyes\n\n", key: "/team/config/manual", route: "/custom/orders"},
		{name: "opt-out", alias: "custom", tty: true, disable: true, answers: "yes\nno\n\nno\nno\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, stack.ManifestFile)
			if err := os.WriteFile(path, []byte(manifest), 0644); err != nil {
				t.Fatal(err)
			}
			args := []string{"stack", "service", "add", service}
			alias := tc.alias
			if alias == "" {
				alias = "sample"
			} else {
				args = append(args, "--as", alias)
			}
			run := func(dry bool, answers string) string {
				t.Helper()
				cmd := append([]string(nil), args...)
				if dry {
					cmd = append(cmd, "--dry-run")
				}
				var out bytes.Buffer
				if err := Run(t.Context(), dir, cmd, strings.NewReader(answers), &out, tc.tty); err != nil {
					t.Fatalf("%s: %v", &out, err)
				}
				return out.String()
			}
			preview := run(true, tc.answers)
			if data, err := os.ReadFile(path); err != nil || string(data) != manifest {
				t.Fatal("dry-run changed the stack")
			}
			if !tc.disable {
				for _, want := range []string{"/team/config/" + alias, "/api/" + alias, "/team/http", "/team/gateway/routes", "/team/grpc"} {
					if !strings.Contains(preview, want) {
						t.Errorf("missing %s in preview: %s", want, preview)
					}
				}
			}
			run(false, tc.answers)
			m, err := stack.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			s := m.Services[alias]
			wantKey, wantRoute := tc.key, tc.route
			if wantKey == "" {
				wantKey, wantRoute = "/team/config/"+alias, "/api/"+alias
			}
			if tc.disable {
				if s.ConfigKey != "" || s.HTTP != nil || s.GRPC != nil && s.GRPC.Register {
					t.Fatalf("explicit opt-out lost: %+v", s)
				}
			} else if s.ConfigKey != wantKey || s.HTTP == nil || s.HTTP.Publish != "" || s.HTTP.Route == nil ||
				s.HTTP.Route.Prefix != wantRoute || s.HTTP.Route.StripPrefix != (tc.route == "") || s.GRPC == nil || !s.GRPC.Register {
				t.Fatalf("missing inherited bindings: %+v", s)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			run(false, "")
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("repeat add changed saved bindings")
			}
		})
	}
}

func TestStackServiceCheckoutFlags(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(root, stack.ManifestFile)
	const initial = "schemaVersion: 1\nname: dao\n"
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

func TestStackDevUsage(t *testing.T) {
	for _, args := range [][]string{{"stack", "dev"}, {"stack", "dev", "one", "two"}} {
		err := Run(t.Context(), t.TempDir(), args, nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "stack dev <alias>") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	var out bytes.Buffer
	if err := Run(t.Context(), t.TempDir(), []string{"stack", "dev", "--help", "--lang=zh"}, nil, &out, false); err != nil || !strings.Contains(out.String(), "服务别名") {
		t.Fatalf("%s: %v", out.String(), err)
	}
}

func TestSelectStackGo(t *testing.T) {
	installed := []stack.LocalSDK{{Version: "go1.26.11", Root: "/first"}, {Version: "go1.27.4", Root: "/newer"}}
	for _, tc := range []struct{ input, want string }{{"\n", ""}, {"1\n", "/first"}, {"9\n2\n", "/newer"}, {"0\n", ""}} {
		var out bytes.Buffer
		p := &stackPrompts{lang: "zh", read: newPromptReader(t.Context(), "zh", strings.NewReader(tc.input), &out), output: &out}
		got, err := p.selectGo(installed)
		if err != nil || got != tc.want || !strings.Contains(out.String(), "go1.27.4") || !strings.Contains(out.String(), ".go/") {
			t.Fatalf("input %q: got %q, %v; output %s", tc.input, got, err, out.String())
		}
	}
}

func TestStackConfigRender(t *testing.T) {
	root := t.TempDir()
	service := moduleFixture(t, "http", "config-center", "gateway")
	source := filepath.Join(service, "source.yaml")
	const raw = "app: {name: orders}\nserver: {http: {enabled: true, port: 8081}}\nhello: {limit: 1}\n"
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(source, raw)
	write(filepath.Join(root, "seed.yaml"), "hello: {limit: 9}\n")
	edge := filepath.Join(root, "edge")
	write(filepath.Join(edge, "go.mod"), "module example.org/edge\n")
	write(filepath.Join(edge, "deploy/docker/gateway.Dockerfile"), "FROM scratch\n")
	write(filepath.Join(edge, "gateway.yaml"), "server: {read_timeout: 37s}\n")
	write(filepath.Join(root, stack.ManifestFile), `schemaVersion: 1
name: shop
backends: {shared: {driver: etcd, mode: managed, members: 1}}
configCenter: {backend: shared, keyPrefix: /config}
gateway:
  mode: managed
  path: edge
  listen: 127.0.0.1:8080
  discovery: static
  configFrom: {type: etcd, backend: shared, key: /gateway}
services:
  order:
    path: `+service+`
    configFile: source.yaml
    configKey: /config/order
    seedFile: seed.yaml
    http: {route: {prefix: /orders, stripPrefix: true}}
`)
	t.Setenv("PATH", t.TempDir())
	render := func(alias, dest string) error {
		t.Helper()
		var log bytes.Buffer
		return Run(t.Context(), root, []string{"stack", "config", "render", alias, "--out", dest}, nil, &log, false)
	}
	for alias, fields := range map[string][]string{
		"order":   {"limit: 9", "host: 0.0.0.0", "name: orders"},
		"gateway": {"read_timeout: 37s", "prefix: /orders", "service: orders", "host: order", "port: 8081"},
	} {
		out := filepath.Join(root, alias+".yaml")
		if err := render(alias, out); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range fields {
			if !bytes.Contains(got, []byte(want)) {
				t.Errorf("%s missing %q in %s", alias, want, got)
			}
		}
		info, err := os.Stat(out)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("output mode: %v, %v", info, err)
		}
		if err := render(alias, out); err == nil {
			t.Fatal("overwrote existing output")
		}
	}
	link := filepath.Join(root, "source-link")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{source, link} {
		if err := render("order", path); err == nil {
			t.Fatalf("overwrote %s", path)
		}
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != raw {
		t.Fatal("source changed", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".goairix")); !os.IsNotExist(err) {
		t.Fatalf("unexpected runtime state: %v", err)
	}
	manifestPath := filepath.Join(root, stack.ManifestFile)
	before, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("unrelated checkouts", func(t *testing.T) {
		write(manifestPath, string(before)+"  missing: {path: missing}\n  broken: {path: broken}\n")
		write(filepath.Join(root, "broken", "go.mod"), "invalid module\n")
		for _, alias := range []string{"gateway", "order"} {
			dest := filepath.Join(root, "scoped-"+alias+".yaml")
			if err := render(alias, dest); err != nil {
				t.Error(err)
				continue
			}
			got, err := os.ReadFile(dest)
			reference, refErr := os.ReadFile(filepath.Join(root, alias+".yaml"))
			if err != nil || refErr != nil || !bytes.Equal(got, reference) {
				t.Fatalf("%s output changed with unrelated services: %v, %v", alias, err, refErr)
			}
		}
	})
	t.Run("unrelated gateway policy", func(t *testing.T) {
		write(manifestPath, string(before))
		write(filepath.Join(edge, "gateway.yaml"), "routes: invalid\n")
		defer write(filepath.Join(edge, "gateway.yaml"), "server: {read_timeout: 37s}\n")
		if err := render("order", filepath.Join(root, "only-order.yaml")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("conflicting manifest route", func(t *testing.T) {
		write(manifestPath, string(before)+"  other: {path: missing, http: {route: {prefix: /orders}}}\n")
		dest := filepath.Join(root, "conflict.yaml")
		if err := render("order", dest); err == nil || !strings.Contains(err.Error(), "route conflict") {
			t.Fatalf("expected conflict between declared routes, got %v", err)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("unexpected output: %v", err)
		}
	})
	t.Run("unrelated symlink overlaps a required checkout", func(t *testing.T) {
		for _, checkout := range []string{service, edge} {
			link := filepath.Join(t.TempDir(), "another-service")
			if err := os.Symlink(checkout, link); err != nil {
				t.Fatal(err)
			}
			write(manifestPath, string(before)+"  other: {path: "+link+"}\n")
			out := filepath.Join(t.TempDir(), "order.yaml")
			if err := render("order", out); err == nil || !strings.Contains(err.Error(), "identity conflict") {
				t.Fatalf("render accepted overlapping checkout %s: %v", checkout, err)
			}
		}
	})
	// Both commands must reject an absent routed checkout, even when its clone URL is known.
	write(manifestPath, strings.Replace(string(before), "path: "+service, "path: missing-order\n    repo: https://example.invalid/orders.git\n    branch: main", 1))
	out := filepath.Join(root, "partial.yaml")
	for _, cmd := range [][]string{
		{"render", "order", "--out", out},
		{"render", "gateway", "--out", out},
		{"publish", "gateway", "--file", source},
	} {
		err := Run(t.Context(), root, append([]string{"stack", "config"}, cmd...), nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "missing-order") {
			t.Fatalf("%v accepted missing checkout: %v", cmd, err)
		}
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatalf("partial document: %v", err)
	}
	write(manifestPath, string(before))
	if err := os.Rename(edge, edge+".away"); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing.yaml")
	if err := render("gateway", missing); err == nil || !strings.Contains(err.Error(), "checkout") {
		t.Fatalf("missing checkout: %v", err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("unexpected output: %v", err)
	}

	write(filepath.Join(root, stack.ManifestFile), "schemaVersion: 1\nname: shop\ngateway: {mode: external, baseURL: http://edge:8080, discovery: static, configFrom: {type: file}}\n")
	for _, cmd := range [][]string{{"render", "gateway", "--out", missing}, {"publish", "gateway", "--file", source}} {
		err := Run(t.Context(), root, append([]string{"stack", "config"}, cmd...), nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "external gateway") {
			t.Fatalf("%s: %v", cmd[0], err)
		}
	}

	write(filepath.Join(root, stack.ManifestFile), "schemaVersion: 1\nname: shop\nservices: {gateway: {path: "+service+", configFile: source.yaml}}\n")
	if err := render("gateway", missing); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(missing); err != nil || !bytes.Contains(got, []byte("name: orders")) {
		t.Fatalf("static business service named gateway: %v", err)
	}

}
