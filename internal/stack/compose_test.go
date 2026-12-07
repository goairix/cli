package stack

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackCompose(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/a\ngo 1.26.11\nreplace example.com/b => ../private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalModules(dir); err == nil {
		t.Fatal("accepted replace outside build context")
	}
	if err := os.Mkdir(filepath.Join(dir, "api"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/a\ngo 1.26.11\nreplace example.com/b => ./api\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalModules(dir); err != nil {
		t.Fatal(err)
	}
	cfg := []byte("password: secret\n")
	path, err := immutableConfig(dir, "a", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(path, "secret") {
		t.Fatal("credential in file name")
	}
	again, err := immutableConfig(dir, "a", []byte("changed"))
	if err != nil || again == path {
		t.Fatalf("updating config would change running mount: %s, %v", again, err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(cfg) {
		t.Fatal("previous config changed")
	}
}

func TestCustomBuildRecipe(t *testing.T) {
	src := []byte("FROM golang:1.26.11 AS build\nRUN go version\nFROM build AS copy\nFROM scratch\nCOPY --from=copy /app /app\n")
	expected := "golang@sha256:" + strings.Repeat("a", 64)
	got, err := pinRecipe(src, func(ref string) (string, error) {
		if ref != "golang:1.26.11" {
			t.Fatalf("unexpected image %s", ref)
		}
		return expected, nil
	})
	if err != nil || !strings.Contains(string(got), "FROM "+expected+" AS build") || !strings.Contains(string(got), "FROM build AS copy") {
		t.Fatalf("%s %v", got, err)
	}
}

func TestRuntimeEnvFilesExcludedFromBuildContexts(t *testing.T) {
	root := t.TempDir()
	accounts := filepath.Join(root, "accounts")
	orders := filepath.Join(root, "orders")
	serviceFixture(t, accounts, "accounts", "example.com/accounts")
	serviceFixture(t, orders, "orders", "example.com/orders")
	writeTestFile(t, filepath.Join(accounts, "runtime", "database settings"), "DB_USER=fixture\n")
	writeTestFile(t, filepath.Join(accounts, "#profile[1]"), "PROFILE=fixture\n")
	writeTestFile(t, filepath.Join(accounts, "#profile1"), "keep")
	writeTestFile(t, filepath.Join(accounts, "ci.Dockerfile"), "FROM scratch\nCOPY . /src/\n")
	writeTestFile(t, filepath.Join(accounts, "ci.Dockerfile.dockerignore"), "!runtime/database settings\n")
	if err := os.Symlink("accounts", filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	source := "linked/runtime/database settings"
	m := Manifest{SchemaVersion: 1, Name: "dao", Services: map[string]Service{
		"accounts": {Path: "accounts", EnvFile: "accounts/#profile[1]", Build: &Build{Dockerfile: "ci.Dockerfile"}},
		"orders":   {Path: "orders", EnvFile: source},
	}}
	p, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	r := runtimeState{root: root, dir: t.TempDir(), Owner: strings.Repeat("a", 32)}
	doc, err := r.render(t.Context(), p, imageLock{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"accounts", "orders"} {
		data, err := os.ReadFile(filepath.Join(r.dir, alias+".Dockerfile.dockerignore"))
		if err != nil {
			t.Fatal(err)
		}
		rule := "runtime/database settings"
		got := strings.Split(strings.TrimSpace(string(data)), "\n")
		if alias == "accounts" && (got[0] != "!"+rule || got[len(got)-1] != rule) {
			t.Fatalf("missing final build exclusion for %s: %q", alias, data)
		}
		if alias == "orders" && strings.Contains(string(data), rule) {
			t.Fatal("excluded an unrelated path in a different build context")
		}
	}
	binding := doc.Services["orders"]["env_file"].([]any)[0].(map[string]any)
	if binding["path"] != filepath.Join(root, source) {
		t.Fatal("lost runtime env_file", binding)
	}
	if os.Getenv("GOAIRIX_STACK_E2E") == "1" {
		out := t.TempDir()
		cmd := exec.CommandContext(t.Context(), "docker", "build", "-f", filepath.Join(r.dir, "accounts.Dockerfile"),
			"--output", "type=local,dest="+out, accounts)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, output)
		}
		for _, name := range []string{"runtime/database settings", "#profile[1]"} {
			if _, err := os.Stat(filepath.Join(out, "src", name)); !os.IsNotExist(err) {
				t.Fatalf("export contains envFile %q: %v", name, err)
			}
		}
		if _, err := os.Stat(filepath.Join(out, "src", "#profile1")); err != nil {
			t.Fatalf("ignored unrelated file: %v", err)
		}
	}
}

func TestBuildSkipsMissingUnrelatedEnv(t *testing.T) {
	root := t.TempDir()
	service := filepath.Join(root, "orders")
	if err := os.Mkdir(service, 0700); err != nil {
		t.Fatal(err)
	}
	services := map[string]Service{"users": {Path: "users", EnvFile: "local/users.env"}}
	rules, err := buildEnvRules(root, service, services)
	if err != nil || len(rules) != 0 {
		t.Fatalf("unrelated missing directory: %v %v", rules, err)
	}
	if err := os.Symlink(service, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	services["users"] = Service{EnvFile: "linked/configs/private"}
	if _, err := buildEnvRules(root, service, services); err == nil {
		t.Fatal("accepted unresolved in-context binding")
	}
}
