package scaffold

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAddPreview(t *testing.T) {
	root := t.TempDir()
	if _, err := PlanAdd(context.Background(), root, []string{"redis"}); err == nil || !strings.Contains(err.Error(), ".goairix.yaml") {
		t.Fatalf("missing record: %v", err)
	}
	base := []byte("server:\n  port: 80\n")
	local := []byte("# chosen port\nserver:\n  port: 4000 # mine\n")
	target := append(bytes.Clone(base), []byte("redis:\n  enabled: false\n")...)
	out, keys, err := mergeContent("configs/app.yaml", base, local, target)
	if err != nil || !bytes.Contains(out, []byte("4000 # mine")) || !slices.Contains(keys, "redis.enabled") {
		t.Fatalf("merge: %s %v %v", out, keys, err)
	}
}

func TestAddConflicts(t *testing.T) {
	_, _, err := mergeContent("configs/app.yaml", []byte("http: {}\n"), []byte("http: {}\nredis:\n  password: private-value\n"), []byte("http: {}\nredis:\n  password: template-value\n"))
	if err == nil || !strings.Contains(err.Error(), "redis.password") || strings.Contains(err.Error(), "value") {
		t.Fatalf("conflict: %v", err)
	}
}

func TestMergeEnvExampleAddsOnlyMissingKeys(t *testing.T) {
	const base = "# INSTANCE_ID=demo-a\n# CONFIG_CENTER_TYPE=static\n"
	const health = "# SERVER_HEALTH_ENABLED=true\n# SERVER_HEALTH_PORT=5000\n"
	target := strings.Replace(base, "# CONFIG_CENTER_TYPE", health+"# CONFIG_CENTER_TYPE", 1)
	for _, tc := range []struct {
		name    string
		local   string
		missing string
	}{
		{"edited adjacent value", "# INSTANCE_ID=user-a\n# CONFIG_CENTER_TYPE=static\n", health},
		{"custom active port", "# INSTANCE_ID=user-a\nexport SERVER_HEALTH_PORT=5050\n# my notes", "# SERVER_HEALTH_ENABLED=true\n"},
		{"commented and active keys", "# SERVER_HEALTH_PORT = 5050\r\nSERVER_HEALTH_ENABLED=false", ""},
		{"colon assignment", "SERVER_HEALTH_PORT: 5055\n", "# SERVER_HEALTH_ENABLED=true\n"},
		{"colon multiline", "export SERVICE.NOTES: \"first\nSERVER_HEALTH_ENABLED=true\nlast\"\n", health},
		{"CRLF", "# INSTANCE_ID=user-a\r\n", strings.ReplaceAll(health, "\n", "\r\n")},
		{"key inside quoted value", "export NOTES=\"multiline\nSERVER_HEALTH_PORT=unused\n\"\n", health},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := mergeContent(".env.example", []byte(base), []byte(tc.local), []byte(target))
			want := tc.local
			if tc.missing != "" && !strings.HasSuffix(want, "\n") {
				want += "\n"
			}
			want += tc.missing
			if err != nil || string(got) != want {
				t.Fatalf("merge got %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestMergeEnvExampleAddsDocumentedSettings(t *testing.T) {
	const base = "# SERVER_HTTP_PORT=8080\n"
	const block = "\n# SERVER_WEBSOCKET_PORT=4000\n# HS256 tokens require an issuer.\n# SECURITY_JWT_ISSUER=\n"
	for _, tc := range []struct{ local, want string }{
		{"# SERVER_HTTP_PORT=8181\n", block},
		{"# SERVER_HTTP_PORT=8181\nSECURITY_JWT_ISSUER=mine\nSERVER_WEBSOCKET_PORT=4001\n", ""},
	} {
		got, _, err := mergeContent(".env.example", []byte(base), []byte(tc.local), []byte(base+block))
		if err != nil || string(got) != tc.local+tc.want {
			t.Fatalf("documented additions: %q, %v", got, err)
		}
	}
}

func TestMergeEnvExampleRetainsConflictForChangedDefaults(t *testing.T) {
	_, _, err := mergeContent(".env.example", []byte("PORT=1\n"), []byte("PORT=2\n"), []byte("PORT=3\n"))
	if err == nil {
		t.Fatal("conflicting edits to the same default must be reported")
	}
}

func TestMergeModuleKeepsUpgrade(t *testing.T) {
	base := []byte("module example.org/test\n\ngo 1.25\n\nrequire example.org/a v1.0.0\n")
	local := bytes.ReplaceAll(base, []byte("v1.0.0"), []byte("v1.3.0"))
	target := append(bytes.Clone(base), []byte("require example.org/b v1.0.1\n")...)
	got, _, err := mergeContent("go.mod", base, local, target)
	if err != nil || !bytes.Contains(got, []byte("v1.3.0")) || !bytes.Contains(got, []byte("example.org/b v1.0.1")) {
		t.Fatalf("%s, %v", got, err)
	}
}

func TestMergeWireSet(t *testing.T) {
	base := []byte("package di\nvar Providers = wire.NewSet(NewHTTP)\n")
	local := bytes.ReplaceAll(base, []byte("NewHTTP)"), []byte("NewHTTP, UserProvider)"))
	target := bytes.ReplaceAll(base, []byte("NewHTTP)"), []byte("NewHTTP, NewRedis)"))
	got, _, err := mergeContent("internal/di/wire.go", base, local, target)
	if err != nil || !bytes.Contains(got, []byte("UserProvider")) || !bytes.Contains(got, []byte("NewRedis")) {
		t.Fatalf("%s, %v", got, err)
	}
}

func TestAddRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skip(err)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := readState(r, "linked/new.go"); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestAddOnEditedProject(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p := Project{Name: "demo", Module: "test.example/demo", CLIVersion: Version, Template: pack.Lock, SchemaVersion: 1, Components: []string{"http"}}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	for path, file := range files {
		dest := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, file.Data, file.Mode); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	cmd = exec.Command("git", "add", ".")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	index, err := os.ReadFile(filepath.Join(root, ".git/index"))
	if err != nil {
		t.Fatal(err)
	}
	config := ""
	for name := range files {
		if strings.HasPrefix(name, "configs/") && strings.HasSuffix(name, ".yaml") {
			config = name
			break
		}
	}
	if config == "" {
		t.Fatal("missing config")
	}
	// Projects checked out before LF attributes also carry local CRLF edits.
	makefile := append([]byte("# local build target\n"), files["Makefile"].Data...)
	writeFixture(t, root, "Makefile", bytes.ReplaceAll(makefile, []byte("\n"), []byte("\r\n")), 0644)
	old := append([]byte("# my server\n"), files[config].Data...)
	old = bytes.ReplaceAll(old, []byte("\n"), []byte("\r\n"))
	if err := os.WriteFile(filepath.Join(root, config), old, 0600); err != nil {
		t.Fatal(err)
	}
	changes, err := PlanAdd(context.Background(), root, []string{"redis", "grpc-server"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changes.Paths(), config) {
		t.Fatal(changes.Paths())
	}
	now, err := os.ReadFile(filepath.Join(root, config))
	if err != nil || !bytes.Equal(now, old) {
		t.Fatal("preview changed config")
	}
	if err := applyChanges(context.Background(), root, changes, func(context.Context, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(root, ".git/index"))
	if err != nil || !bytes.Equal(index, after) {
		t.Fatal("index changed")
	}
	now, err = os.ReadFile(filepath.Join(root, config))
	if err != nil || !bytes.Contains(now, []byte("# my server")) {
		t.Fatal("comment lost")
	}
	makefile, err = os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil || !bytes.Contains(makefile, []byte("# local build target\r\n")) || !bytes.Contains(makefile, []byte("proto-gen:\r\n")) {
		t.Fatalf("missing local or generated target in merged Makefile: %v", err)
	}
	changes, err = PlanAdd(context.Background(), root, []string{"redis", "grpc-server"})
	if err != nil || len(changes.Paths()) != 0 {
		t.Fatalf("repeat changes %v %v", changes.Paths(), err)
	}
}

func TestMergeIndependentStructFields(t *testing.T) {
	base := []byte("package di\ntype App struct { Logger string }\n")
	local := []byte("package di\ntype App struct { Logger string; Billing bool }\n")
	target := []byte("package di\ntype App struct { Logger string; Client int }\n")
	result, _, err := mergeContent("internal/di/app.go", base, local, target)
	if err != nil || !bytes.Contains(result, []byte("Billing")) || !bytes.Contains(result, []byte("Client")) {
		t.Fatalf("%s: %v", result, err)
	}
}

func TestAddPreservesMultipleYAMLDocuments(t *testing.T) {
	_, _, err := mergeContent("configs/config.yaml", []byte("http: {}\n"), []byte("http: {}\n---\nprivate: deployed\n"), []byte("http: {}\nredis: {}\n"))
	if err == nil || strings.Contains(err.Error(), "deployed") {
		t.Fatalf("preview accepted a lossy merge: %v", err)
	}
}

func TestAddDatabaseRequiresMigrationOptIn(t *testing.T) {
	base := []byte("server: {}\n")
	next := append(bytes.Clone(base), []byte("database:\n  enabled: true\n  migration:\n    enabled: true\n")...)
	merged, _, err := mergeContent("configs/config.yaml", base, base, next)
	if err != nil || bytes.Count(merged, []byte("enabled: false")) != 2 {
		t.Fatalf("database and migration must be opt-in: %s, %v", merged, err)
	}
	changed := append(bytes.Clone(next), []byte("redis:\n  enabled: true\n")...)
	merged, _, err = mergeContent("configs/config.yaml", next, next, changed)
	if err != nil || bytes.Count(merged, []byte("enabled: true")) != 2 {
		t.Fatalf("existing database settings changed: %s, %v", merged, err)
	}
}

func TestAddGRPCPublicationRequiresOptIn(t *testing.T) {
	base := []byte("server: {}\n")
	target := []byte("server: {}\netcd:\n  grpc:\n    addr: localhost:2379\n")
	out, keys, err := mergeYAML("configs/config.yaml", base, base, target, true)
	if err != nil || !slices.Contains(keys, "etcd.grpc.enabled") || !bytes.Contains(out, []byte("enabled: false")) {
		t.Fatalf("got %s %v %v", out, keys, err)
	}
	custom := []byte("server: {}\netcd:\n  grpc:\n    enabled: true\n")
	out, _, err = mergeYAML("configs/config.yaml", base, custom, target, true)
	if err != nil || !bytes.Contains(out, []byte("enabled: true")) {
		t.Fatalf("lost user's explicit choice: %s, %v", out, err)
	}
}

func TestMergeModuleAddsContractAlongsideLocalReplacement(t *testing.T) {
	base := []byte("module corp.example/service/v2\n\ngo 1.26.11\n")
	local := append(bytes.Clone(base), []byte("\nrequire example.org/local v1.0.0\n\nreplace example.org/local => ../local\n")...)
	target := append(bytes.Clone(base), []byte("\nrequire corp.example/service/api v0.0.0\n\nreplace corp.example/service/api => ./api\n")...)
	got, err := mergeModule(base, local, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, directive := range []string{"example.org/local v1.0.0", "example.org/local => ../local", "corp.example/service/api v0.0.0", "corp.example/service/api => ./api"} {
		if !strings.Contains(string(got), directive) {
			t.Fatalf("lost %q in %s", directive, got)
		}
	}
	local = append(local, []byte("replace corp.example/service/api => ../fork\n")...)
	if _, err := mergeModule(base, local, target); err == nil {
		t.Fatal("overwrote conflicting local API replacement")
	}
}

func TestInstallSkillInCRLFCheckout(t *testing.T) {
	root := t.TempDir()
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := InstallSkill(r); err != nil {
		t.Fatal(err)
	}
	guide, err := r.ReadFile(SkillPath)
	if err != nil {
		t.Fatal(err)
	}
	crlf := bytes.ReplaceAll(guide, []byte("\n"), []byte("\r\n"))
	writeFixture(t, root, SkillPath, crlf, 0644)
	if err := InstallSkill(r); err != nil {
		t.Fatal(err)
	}
	got, err := r.ReadFile(SkillPath)
	if err != nil || !bytes.Equal(got, crlf) {
		t.Fatalf("changed checked-out skill: %v", err)
	}
	writeFixture(t, root, SkillPath, append(crlf, []byte("local edit")...), 0644)
	if err := InstallSkill(r); err == nil {
		t.Fatal("expected a conflict with edited skill")
	}
}
