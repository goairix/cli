package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func assertJSONKeys(t *testing.T, raw []byte, required []string, allowed []string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("invalid JSON output: %v\nraw:\n%s", err, string(raw))
	}
	for _, k := range required {
		if _, ok := m[k]; !ok {
			t.Errorf("missing required JSON key %q in:\n%s", k, string(raw))
		}
	}
	allowedSet := make(map[string]bool, len(required)+len(allowed))
	for _, k := range required {
		allowedSet[k] = true
	}
	for _, k := range allowed {
		allowedSet[k] = true
	}
	for k := range m {
		if !allowedSet[k] {
			t.Errorf("unexpected JSON key %q (schema drift?) in:\n%s", k, string(raw))
		}
	}
	return m
}

func assertSubObjectKeys(t *testing.T, v any, name string, required []string, allowed []string) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	return assertJSONKeys(t, b, required, allowed)
}

// setupContractWorkspace creates a minimal self-contained v2 workspace with two services
// (user with http+grpc-server+health, order with http+grpc-client+health) and a static route + grpc edge,
// without needing network or Docker.
func setupContractWorkspace(t *testing.T) (wsDir, userDir, orderDir string) {
	t.Helper()
	// Ensure scaffold.Create produces a clean initial git commit even on CI runners without global git identity.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Contract Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "contract@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Contract Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "contract@example.org")

	wsDir = t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	renderSvc := func(name, mod string, comps []string) string {
		dir := filepath.Join(wsDir, name)
		p, err := scaffold.NewProject(pack, name, mod, comps)
		if err != nil {
			t.Fatal(err)
		}
		if err := scaffold.Create(t.Context(), wsDir, p); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	userDir = renderSvc("user", "example.com/shop/user", []string{"http", "grpc-server", "health"})
	orderDir = renderSvc("order", "example.com/shop/order", []string{"http", "grpc-client", "health"})

	manifest := `schemaVersion: 2
name: shop
gateway:
  enabled: true
  listen: "127.0.0.1:18080"
  discovery: static
services:
  user:
    path: ./user
    ports:
      http: 18081
      grpc: 19091
      health: 18181
    route:
      prefix: /api/user
  order:
    path: ./order
    ports:
      http: 18082
      health: 18182
    route:
      prefix: /api/order
    grpcClients:
      user:
        target: user
`
	if err := os.WriteFile(filepath.Join(wsDir, stack.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	return wsDir, userDir, orderDir
}

// TestJSONContracts locks the public JSON schema of all 16 JSON-producing commands
// documented in docs/compatibility.md.
func TestJSONContracts(t *testing.T) {
	wsDir, userDir, _ := setupContractWorkspace(t)

	t.Run("version", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"version", "--json"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"cli_version", "template"},
			[]string{"go_version", "vcs_revision", "vcs_modified"},
		)
		assertSubObjectKeys(t, top["template"], "template",
			[]string{"version", "sha256", "app_commit"},
			nil,
		)
	})

	t.Run("doctor", func(t *testing.T) {
		var out bytes.Buffer
		// doctor may return an error if required tools are missing in a stripped CI env,
		// but it must still write valid JSON matching the schema.
		_ = Run(t.Context(), wsDir, []string{"doctor", "--json"}, nil, &out, false)
		top := assertJSONKeys(t, out.Bytes(), []string{"ok", "tools"}, nil)
		tools, ok := top["tools"].([]any)
		if !ok || len(tools) == 0 {
			t.Fatalf("expected non-empty tools array, got %T (%v)", top["tools"], top["tools"])
		}
		for i, item := range tools {
			assertSubObjectKeys(t, item, "tools["+string(rune('0'+i))+"]",
				[]string{"name", "required", "ok"},
				[]string{"path", "version", "hint"},
			)
		}
	})

	t.Run("check", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), userDir, []string{"check", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("check --json: %v\n%s", err, out.String())
		}
		assertJSONKeys(t, out.Bytes(),
			[]string{"name", "path", "module", "template_version", "latest_template", "template_up_to_date"},
			[]string{"alias", "staged_only", "skill_status", "hooks_configured", "golangci_present", "goairix_deps", "ddd_violations", "local_replace_violations", "placeholder_deps"},
		)
	})

	t.Run("proto status", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), userDir, []string{"proto", "status", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("proto status --json: %v\n%s", err, out.String())
		}
		assertJSONKeys(t, out.Bytes(),
			[]string{"service_dir", "api_module", "unreleased_commits", "dirty"},
			[]string{"alias", "latest_tag", "latest_version"},
		)
	})

	t.Run("stack status", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "status", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack status --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"name", "root", "services"},
			[]string{"infra", "gateway"},
		)
		assertSubObjectKeys(t, top["gateway"], "gateway",
			[]string{"path", "listen", "discovery", "config_mode", "running", "ready"},
			[]string{"config_key", "pid", "pending_clone", "git_branch", "git_dirty"},
		)
		services, ok := top["services"].([]any)
		if !ok || len(services) != 2 {
			t.Fatalf("expected 2 services, got %v", top["services"])
		}
		for _, svc := range services {
			assertSubObjectKeys(t, svc, "service",
				[]string{"alias", "path", "running", "ready", "config_mode"},
				[]string{"app_name", "module", "pid", "pending_clone", "route", "ports", "git_branch", "git_dirty"},
			)
		}
	})

	t.Run("stack routes", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "routes", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack routes --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"workspace", "gateway_enabled"},
			[]string{"gateway_listen", "gateway_route_prefix", "gateway_discovery", "gateway_config_mode", "http_routes", "endpoints", "grpc_edges"},
		)
		routes := top["http_routes"].([]any)
		if len(routes) != 2 {
			t.Fatalf("expected 2 http_routes, got %d", len(routes))
		}
		assertSubObjectKeys(t, routes[0], "http_routes[0]",
			[]string{"prefix", "service", "app_name", "strip_prefix"},
			[]string{"gateway_url", "upstream"},
		)
		endpoints := top["endpoints"].([]any)
		assertSubObjectKeys(t, endpoints[0], "endpoints[0]",
			[]string{"alias", "app_name"},
			[]string{"http", "grpc", "websocket", "health"},
		)
		edges := top["grpc_edges"].([]any)
		if len(edges) != 1 {
			t.Fatalf("expected 1 grpc_edge, got %d", len(edges))
		}
		assertSubObjectKeys(t, edges[0], "grpc_edges[0]",
			[]string{"from", "key", "to"},
			[]string{"endpoint"},
		)
	})

	t.Run("stack check", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "check", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack check --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"workspace", "services"},
			[]string{"dep_drifts"},
		)
		services := top["services"].([]any)
		if len(services) != 2 {
			t.Fatalf("expected 2 services, got %d", len(services))
		}
		assertSubObjectKeys(t, services[0], "services[0]",
			[]string{"name", "path", "module", "template_version", "latest_template", "template_up_to_date"},
			[]string{"alias", "staged_only", "skill_status", "hooks_configured", "golangci_present", "goairix_deps", "ddd_violations", "local_replace_violations", "placeholder_deps"},
		)
	})

	t.Run("stack proto status", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "proto", "status", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack proto status --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"workspace", "providers", "consumers"},
			[]string{"go_work"},
		)
		providers := top["providers"].([]any)
		if len(providers) != 1 {
			t.Fatalf("expected 1 provider (user), got %d", len(providers))
		}
		assertSubObjectKeys(t, providers[0], "providers[0]",
			[]string{"service_dir", "api_module", "unreleased_commits", "dirty"},
			[]string{"alias", "latest_tag", "latest_version"},
		)
	})

	t.Run("stack env --format json", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "env", "user", "--format", "json"}, nil, &out, false); err != nil {
			t.Fatalf("stack env --format json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"alias", "work_dir", "config_path", "args", "env"},
			[]string{"ports", "listen"},
		)
		if top["ports"] != nil {
			assertSubObjectKeys(t, top["ports"], "ports",
				nil,
				[]string{"http", "grpc", "ws", "health"},
			)
		}
	})

	t.Run("stack go status", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "go", "status", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack go status --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"workspace", "root", "target_version", "mode", "ready"},
			[]string{"active_version", "active_root", "warning", "private_sdks", "services"},
		)
		if svcs, ok := top["services"].([]any); ok && len(svcs) > 0 {
			assertSubObjectKeys(t, svcs[0], "services[0]",
				[]string{"alias", "path"},
				[]string{"go_root"},
			)
		}
	})

	t.Run("stack go list", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "go", "list", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack go list --json: %v\n%s", err, out.String())
		}
		assertJSONKeys(t, out.Bytes(),
			[]string{"target_version"},
			[]string{"active_root", "private_sdks", "local_sdks"},
		)
	})

	t.Run("stack go env --format json", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "go", "env", "--format", "json"}, nil, &out, false); err != nil {
			t.Fatalf("stack go env --format json: %v\n%s", err, out.String())
		}
		assertJSONKeys(t, out.Bytes(),
			[]string{"version", "goroot", "bin_dir", "gotoolchain"},
			nil,
		)
	})

	t.Run("context workspace", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"context", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("context --json (workspace): %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "root", "workspace_root", "cli", "workspace"},
			[]string{"warnings"},
		)
		if top["mode"] != "workspace" {
			t.Fatalf("expected mode=workspace, got %v", top["mode"])
		}
		assertSubObjectKeys(t, top["cli"], "cli",
			[]string{"cli_version", "template_version", "app_commit"},
			nil,
		)
		wsObj := assertSubObjectKeys(t, top["workspace"], "workspace",
			[]string{"status", "routes", "check", "proto", "agent_docs"},
			[]string{"components"},
		)
		assertSubObjectKeys(t, wsObj["agent_docs"], "agent_docs",
			[]string{"agents_md", "claude_md", "gemini_md", "skill_md"},
			nil,
		)
	})

	t.Run("stack context", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "context", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack context --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "root", "workspace_root", "cli", "workspace"},
			[]string{"warnings"},
		)
		if top["mode"] != "workspace" {
			t.Fatalf("expected mode=workspace, got %v", top["mode"])
		}
	})

	t.Run("context service", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), userDir, []string{"context", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("context --json (service): %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "root", "workspace_root", "cli", "service"},
			[]string{"warnings"},
		)
		if top["mode"] != "service" {
			t.Fatalf("expected mode=service, got %v", top["mode"])
		}
		svcObj := assertSubObjectKeys(t, top["service"], "service",
			[]string{"report", "components", "agent_docs"},
			[]string{"proto"},
		)
		if svcObj["proto"] == nil {
			t.Fatalf("expected proto status included for grpc-server service")
		}
	})

	t.Run("context empty", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), t.TempDir(), []string{"context", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("context --json (empty): %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "root", "cli", "warnings"},
			[]string{"workspace_root"},
		)
		if top["mode"] != "empty" {
			t.Fatalf("expected mode=empty, got %v", top["mode"])
		}
	})

	t.Run("build", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), userDir, []string{"build", "--dry-run", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("build --dry-run --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "dry_run", "targets"},
			[]string{"workspace"},
		)
		if top["mode"] != "service" {
			t.Fatalf("expected mode=service, got %v", top["mode"])
		}
		targets, ok := top["targets"].([]any)
		if !ok || len(targets) != 1 {
			t.Fatalf("expected 1 target, got %#v", top["targets"])
		}
		assertSubObjectKeys(t, targets[0], "targets[0]",
			[]string{"alias", "dir", "dockerfile", "image", "tag", "platforms", "command", "built"},
			[]string{"app_name", "push", "output_path", "build_args", "secrets", "ssh", "duration_ms"},
		)
	})

	t.Run("stack build", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "build", "--dry-run", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("stack build --dry-run --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"mode", "workspace", "dry_run", "targets"},
			nil,
		)
		if top["mode"] != "workspace" {
			t.Fatalf("expected mode=workspace, got %v", top["mode"])
		}
		targets, ok := top["targets"].([]any)
		if !ok || len(targets) < 2 {
			t.Fatalf("expected >= 2 targets, got %#v", top["targets"])
		}
		assertSubObjectKeys(t, targets[0], "targets[0]",
			[]string{"alias", "dir", "dockerfile", "image", "tag", "platforms", "command", "built"},
			[]string{"app_name", "push", "output_path", "build_args", "secrets", "ssh", "duration_ms"},
		)
	})

	t.Run("adopt", func(t *testing.T) {
		legacyDir := filepath.Join(t.TempDir(), "legacy-svc")
		createUnadoptedServiceFixture(t, legacyDir, "legacy-svc", "example.com/shop/legacy-svc")
		var out bytes.Buffer
		if err := Run(t.Context(), legacyDir, []string{"adopt", "--dry-run", "--json"}, nil, &out, false); err != nil {
			t.Fatalf("adopt --dry-run --json: %v\n%s", err, out.String())
		}
		assertJSONKeys(t, out.Bytes(),
			[]string{"name", "path", "module", "mode", "config_file", "components", "supports_config_flag", "supports_config_env", "has_wire", "has_ddd_layout", "has_dockerfile", "has_golangci"},
			[]string{"app_name", "skill_installed", "dry_run", "warnings"},
		)
	})
}

func TestUnifiedBoolFlagParsing(t *testing.T) {
	wsDir, userDir, _ := setupContractWorkspace(t)

	// 1. --json=false produces human output (not JSON); --json=true produces JSON.
	for _, tc := range []struct {
		name string
		dir  string
		args []string
	}{
		{"version", wsDir, []string{"version"}},
		{"context", wsDir, []string{"context"}},
		{"check", userDir, []string{"check"}},
		{"proto status", userDir, []string{"proto", "status"}},
		{"stack status", wsDir, []string{"stack", "status"}},
		{"stack routes", wsDir, []string{"stack", "routes"}},
		{"stack context", wsDir, []string{"stack", "context"}},
		{"stack check", wsDir, []string{"stack", "check"}},
		{"stack go status", wsDir, []string{"stack", "go", "status"}},
		{"stack go list", wsDir, []string{"stack", "go", "list"}},
		{"stack proto status", wsDir, []string{"stack", "proto", "status"}},
		{"build", userDir, []string{"build", "--dry-run"}},
		{"stack build", wsDir, []string{"stack", "build", "--dry-run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trueOut bytes.Buffer
			if err := Run(t.Context(), tc.dir, append(slices.Clone(tc.args), "--json=true"), nil, &trueOut, false); err != nil {
				t.Fatalf("%v --json=true: %v", tc.args, err)
			}
			if !json.Valid(trueOut.Bytes()) {
				t.Fatalf("%v --json=true produced invalid JSON:\n%s", tc.args, trueOut.String())
			}

			var falseOut bytes.Buffer
			if err := Run(t.Context(), tc.dir, append(slices.Clone(tc.args), "--json=false"), nil, &falseOut, false); err != nil {
				t.Fatalf("%v --json=false: %v", tc.args, err)
			}
			if json.Valid(falseOut.Bytes()) {
				t.Fatalf("%v --json=false should produce human text, got JSON:\n%s", tc.args, falseOut.String())
			}

			var badOut bytes.Buffer
			err := Run(t.Context(), tc.dir, append(slices.Clone(tc.args), "--json=maybe"), nil, &badOut, false)
			if err == nil || !strings.Contains(err.Error(), "--json") || !strings.Contains(err.Error(), "maybe") {
				t.Fatalf("%v --json=maybe: expected invalid boolean error mentioning --json and maybe, got: %v", tc.args, err)
			}

			var zhOut bytes.Buffer
			zhErr := Run(t.Context(), tc.dir, append([]string{"--lang=zh"}, append(slices.Clone(tc.args), "--json=maybe")...), nil, &zhOut, false)
			if zhErr == nil || !strings.Contains(zhErr.Error(), `--json 的值 "maybe" 无效`) {
				t.Fatalf("%v --lang=zh --json=maybe: expected properly ordered zh error, got: %v", tc.args, zhErr)
			}
		})
	}

	// 2. Other hand-parsed bool flags accept =true / =false and reject invalid values.
	for _, tc := range []struct {
		name string
		dir  string
		args []string
		flag string
	}{
		{"check --staged", userDir, []string{"check", "--staged=maybe"}, "--staged"},
		{"adopt --dry-run", userDir, []string{"adopt", "--dry-run=maybe"}, "--dry-run"},
		{"adopt --force", userDir, []string{"adopt", "--force=maybe"}, "--force"},
		{"adopt --skill", userDir, []string{"adopt", "--skill=maybe"}, "--skill"},
		{"add --dry-run", userDir, []string{"add", "redis", "--dry-run=maybe"}, "--dry-run"},
		{"upgrade --dry-run", userDir, []string{"upgrade", "--dry-run=maybe"}, "--dry-run"},
		{"module add --dry-run", userDir, []string{"module", "add", "billing", "--dry-run=maybe"}, "--dry-run"},
		{"proto new --no-gen", userDir, []string{"proto", "new", "billing", "--no-gen=maybe"}, "--no-gen"},
		{"proto release --skip-breaking", userDir, []string{"proto", "release", "v0.1.0", "--skip-breaking=maybe"}, "--skip-breaking"},
		{"stack ide --open", wsDir, []string{"stack", "ide", "vscode", "--open=maybe"}, "--open"},
		{"stack open --no-browser", wsDir, []string{"stack", "open", "--no-browser=maybe"}, "--no-browser"},
		{"stack upgrade --dry-run", wsDir, []string{"stack", "upgrade", "--dry-run=maybe"}, "--dry-run"},
		{"stack deps sync --no-tidy", wsDir, []string{"stack", "deps", "sync", "--no-tidy=maybe"}, "--no-tidy"},
		{"stack link --static", wsDir, []string{"stack", "link", "order", "user", "--static=maybe"}, "--static"},
		{"stack proto sync --dry-run", wsDir, []string{"stack", "proto", "sync", "--dry-run=maybe"}, "--dry-run"},
		{"stack sync --no-go", wsDir, []string{"stack", "sync", "--no-go=maybe"}, "--no-go"},
		{"stack go clean --all", wsDir, []string{"stack", "go", "clean", "--all=maybe"}, "--all"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(t.Context(), tc.dir, tc.args, nil, &out, false)
			if err == nil || !strings.Contains(err.Error(), tc.flag) || !strings.Contains(err.Error(), "maybe") {
				t.Fatalf("%v: expected invalid boolean error mentioning %s and maybe, got: %v", tc.args, tc.flag, err)
			}
		})
	}

	// 3. Dry-run positive check with =true on stack upgrade / stack deps sync / upgrade / proto release.
	for _, tc := range []struct {
		dir  string
		args []string
	}{
		{userDir, []string{"upgrade", "--dry-run=true"}},
		{userDir, []string{"proto", "release", "v0.1.0", "--dry-run=true", "--skip-breaking=true"}},
		{userDir, []string{"proto", "release", "--dry-run=true", "--skip-breaking=true", "patch"}},
		{wsDir, []string{"stack", "upgrade", "--dry-run=true"}},
		{wsDir, []string{"stack", "deps", "sync", "--dry-run=true", "--no-tidy=true"}},
		{wsDir, []string{"stack", "open", "--no-browser=true"}},
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), tc.dir, tc.args, nil, &out, false); err != nil {
			t.Fatalf("%v failed: %v\n%s", tc.args, err, out.String())
		}
	}

	// 4. check --staged --json must populate latest_template consistently with check --json.
	{
		var out bytes.Buffer
		if err := Run(t.Context(), userDir, []string{"check", "--staged=true", "--json=true"}, nil, &out, false); err != nil {
			t.Fatalf("check --staged --json: %v\n%s", err, out.String())
		}
		top := assertJSONKeys(t, out.Bytes(),
			[]string{"name", "path", "module", "template_version", "latest_template", "template_up_to_date", "staged_only"},
			[]string{"alias", "skill_status", "hooks_configured", "golangci_present", "goairix_deps", "ddd_violations", "local_replace_violations", "placeholder_deps"},
		)
		if top["latest_template"] == "" {
			t.Fatalf("expected non-empty latest_template in check --staged --json:\n%s", out.String())
		}
	}

	// 5. stack env --format shell quotes WORKDIR/CONFIG/ARGS for safe shell eval.
	{
		var out bytes.Buffer
		if err := Run(t.Context(), wsDir, []string{"stack", "env", "user", "--format", "shell"}, nil, &out, false); err != nil {
			t.Fatalf("stack env --format shell: %v", err)
		}
		for _, prefix := range []string{`WORKDIR="`, `CONFIG="`, `ARGS="`} {
			if !strings.Contains(out.String(), prefix) {
				t.Fatalf("expected quoted %s in stack env --format shell output:\n%s", prefix, out.String())
			}
		}
	}
}
