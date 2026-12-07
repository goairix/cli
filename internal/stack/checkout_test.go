package stack

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCheckoutMissingServiceBranch(t *testing.T) {
	base := t.TempDir()
	remote, root := filepath.Join(base, "upstream"), filepath.Join(base, "dao")
	serviceFixture(t, remote, "passport", "example.com/passport")
	fixtureGit(t, remote, "init", "-q", "-b", "main")
	fixtureGit(t, remote, "add", ".")
	fixtureGit(t, remote, "-c", "user.name=Fixture", "-c", "user.email=fixture@local", "commit", "-qm", "main")
	fixtureGit(t, remote, "switch", "-qc", "feature/dev")
	writeTestFile(t, filepath.Join(remote, "branch.txt"), "dev\n")
	fixtureGit(t, remote, "add", "branch.txt")
	fixtureGit(t, remote, "-c", "user.name=Fixture", "-c", "user.email=fixture@local", "commit", "-qm", "dev")
	rev := fixtureGit(t, remote, "rev-parse", "HEAD")
	fixtureGit(t, remote, "switch", "-q", "main")
	source := "file://" + filepath.ToSlash(remote)
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: dao\nservices:\n  passport:\n    path: ./projects/passport/\n    repo: "+source+"\n    branch: feature/dev\n")
	m, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreviewPlan(root, m)
	if err != nil || !strings.Contains(p.String(), "feature/dev") {
		t.Fatalf("offline plan: %s %v", p.String(), err)
	}
	service := filepath.Join(root, "projects", "passport")
	if _, err := os.Stat(filepath.Dir(service)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote files", err)
	}
	if _, err := prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, service, "rev-parse", "HEAD"); got != rev {
		t.Fatalf("checked out %s, want %s", got, rev)
	}
	if got := fixtureGit(t, service, "branch", "--show-current"); got != "feature/dev" {
		t.Fatal(got)
	}
	fixtureGit(t, service, "switch", "-qc", "my-changes")
	writeTestFile(t, filepath.Join(service, "branch.txt"), "local work\n")
	if err := os.Rename(remote, remote+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, service, "branch", "--show-current"); got != "my-changes" {
		t.Fatal(got)
	}
	if data, err := os.ReadFile(filepath.Join(service, "branch.txt")); err != nil || string(data) != "local work\n" {
		t.Fatal("overwrote edits", err)
	}
}

func TestMissingCheckoutBoundariesAndRetry(t *testing.T) {
	root := t.TempDir()
	m := Manifest{SchemaVersion: 1, Name: "dao", Services: map[string]Service{}}
	remote := t.TempDir()
	fixtureGit(t, remote, "init", "-q", "-b", "dev")
	fixtureGit(t, remote, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "--allow-empty", "-qm", "unrelated repository")
	fixtureGit(t, remote, "tag", "tag-only")
	base := Service{Path: "passport", Repo: "file://" + filepath.ToSlash(remote), Branch: "dev"}
	for _, bad := range []string{"../outside", ".git/project", ".agents/skills/passport", "local/passport", ".goairix/passport"} {
		s := base
		s.Path = bad
		m.Services["passport"] = s
		if _, err := PreviewPlan(root, m); err == nil {
			t.Fatalf("accepted destination %s", bad)
		}
	}
	for _, branch := range []string{"absent", "tag-only", "dev"} {
		s := base
		s.Branch = branch
		m.Services["passport"] = s
		if _, err := prepareServiceSources(t.Context(), root, m); err == nil {
			t.Fatalf("published invalid checkout from %s", branch)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			t.Fatalf("left checkout or staging files: %v %v", entries, err)
		}
	}
	writeTestFile(t, filepath.Join(root, "passport", "keep"), "user files")
	m.Services["passport"] = base
	if _, err := prepareServiceSources(t.Context(), root, m); err == nil {
		t.Fatal("adopted unrelated existing directory")
	}
	if got, err := os.ReadFile(filepath.Join(root, "passport", "keep")); err != nil || string(got) != "user files" {
		t.Fatal(err)
	}
}

func TestCheckoutBeforeValidatingSharedEnv(t *testing.T) {
	base := t.TempDir()
	root, remote := filepath.Join(base, "stack"), filepath.Join(base, "remote")
	serviceFixture(t, filepath.Join(root, "one"), "one", "example.com/one")
	serviceFixture(t, remote, "two", "example.com/two")
	writeTestFile(t, filepath.Join(remote, "runtime", "shared-settings"), "DEMO=1\n")
	fixtureGit(t, remote, "init", "-qb", "dev")
	fixtureGit(t, remote, "add", ".")
	fixtureGit(t, remote, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "test")
	m := Manifest{SchemaVersion: 1, Name: "test", Services: map[string]Service{
		"one": {Path: "one", EnvFile: "two/runtime/shared-settings"},
		"two": {Path: "two", Repo: remote, Branch: "dev"},
	}}
	if preview, err := PreviewPlan(root, m); err != nil || !strings.Contains(preview.String(), "shared-settings") {
		t.Fatalf("preview of shared env: %s, %v", preview.String(), err)
	}
	if _, err := prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
}

func TestValidateServiceSource(t *testing.T) {
	const repo = "git@github.com:goairix/example-user.git"
	for _, source := range []Service{
		{Repo: repo}, {Branch: "dev"}, {Repo: repo, Branch: "HEAD"}, {Repo: repo, Branch: "dev/.hidden"},
		{Repo: repo, Branch: "dev/"}, {Repo: repo, Branch: "dev.lock"}, {Repo: repo, Branch: "dev@{1}"},
		{Repo: "https://user:secret@example.com/repo", Branch: "dev"}, {Repo: "ext::command", Branch: "dev"},
	} {
		if err := source.ValidateSource(); err == nil {
			t.Errorf("accepted invalid source %+v", source)
		}
	}
}

func TestRejectInvalidCheckoutBeforePublication(t *testing.T) {
	root, remote := t.TempDir(), t.TempDir()
	serviceFixture(t, remote, "hello", "example.com/hello")
	fixtureGit(t, remote, "init", "-qb", "dev")
	fixtureGit(t, remote, "add", ".")
	fixtureGit(t, remote, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "valid")
	fixtureGit(t, remote, "switch", "-qc", "broken")
	fixtureGit(t, remote, "rm", "configs/config.yaml")
	fixtureGit(t, remote, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "missing config")
	s := Service{Path: "hello", Repo: remote, Branch: "broken"}
	m := Manifest{Name: "demo", SchemaVersion: 1, Services: map[string]Service{"hello": s}}
	writeTestFile(t, filepath.Join(root, ".gitignore"), "local/\n")
	if _, err := prepareServiceSources(t.Context(), root, m); err == nil {
		t.Fatal("invalid service accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".gitignore" {
		t.Fatalf("published rejected checkout: %v %v", entries, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || string(b) != "local/\n" {
		t.Fatal("changed ignore rules", err)
	}
	s.Branch = "dev"
	m.Services["hello"] = s
	if _, err := prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
}

func TestManagedGatewayCheckout(t *testing.T) {
	root, upstream := t.TempDir(), t.TempDir()
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: shop\ngateway:\n  mode: managed\n  listen: 127.0.0.1:8080\n  discovery: static\n  routesFrom: {type: file}\n  path: edge\n  repo: "+upstream+"\n  branch: customize\n")
	fixtureGit(t, upstream, "init", "-q", "-b", "customize")
	writeTestFile(t, filepath.Join(upstream, "go.mod"), "module example.org/edge\n\ngo 1.26\n")
	writeTestFile(t, filepath.Join(upstream, "deploy/docker/gateway.Dockerfile"), "ARG GO_IMAGE\nFROM ${GO_IMAGE}\n")
	fixtureGit(t, upstream, "add", ".")
	fixtureGit(t, upstream, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "incomplete gateway")
	m, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreviewPlan(root, m)
	if err != nil || !strings.Contains(p.String(), "customize") {
		t.Fatalf("preview: %s %v", p.String(), err)
	}
	edge := filepath.Join(root, "edge")
	if _, err := prepareServiceSources(t.Context(), root, m); err == nil {
		t.Fatal("published gateway without configuration")
	}
	if _, err := os.Lstat(edge); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(upstream, "gateway.yaml"), "server: {shutdown_timeout: 20s}\n")
	fixtureGit(t, upstream, "add", ".")
	fixtureGit(t, upstream, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "add gateway config")
	if _, err = prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
	if got := fixtureGit(t, edge, "branch", "--show-current"); got != "customize" {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || !strings.Contains(string(b), "/edge/") {
		t.Fatal(string(b), err)
	}
	fixtureGit(t, edge, "switch", "-qc", "local")
	writeTestFile(t, filepath.Join(edge, "gateway.yaml"), "server: {shutdown_timeout: 47s}\n")
	if err := os.Rename(upstream, upstream+".offline"); err != nil {
		t.Fatal(err)
	}
	p, err = prepareServiceSources(t.Context(), root, m)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := gatewayBootstrap(root, p)
	if err != nil || !strings.Contains(string(cfg), "47s") || fixtureGit(t, edge, "branch", "--show-current") != "local" {
		t.Fatalf("local source: %s, %v", cfg, err)
	}
}

func TestGatewayWithMissingBusinessCheckout(t *testing.T) {
	root := t.TempDir()
	remote := t.TempDir()
	serviceFixture(t, remote, "shop-service", "example.com/shop")
	fixtureGit(t, remote, "init", "-q", "-b", "dev")
	fixtureGit(t, remote, "add", ".")
	fixtureGit(t, remote, "-c", "user.name=Test", "-c", "user.email=test@local", "commit", "-qm", "service")
	writeTestFile(t, filepath.Join(root, "edge", "go.mod"), "module example.com/edge\n")
	writeTestFile(t, filepath.Join(root, "edge", "deploy/docker/gateway.Dockerfile"), "FROM scratch\n")
	writeTestFile(t, filepath.Join(root, "edge", "gateway.yaml"), "routes:\n- {name: shop, service: shop-service, prefix: /shop}\n")
	m := Manifest{SchemaVersion: 1, Name: "team", Gateway: &Gateway{Mode: "managed", Listen: "127.0.0.1:8080", Path: "edge", Discovery: "static", ConfigFrom: ConfigFrom{Type: "file"}}, Services: map[string]Service{"shop": {Path: "shop", Repo: remote, Branch: "dev", HTTP: &HTTPBinding{Route: &Route{Prefix: "/shop"}}}}}
	if _, err := PreviewPlan(root, m); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareServiceSources(t.Context(), root, m); err != nil {
		t.Fatal(err)
	}
}

func TestOldStackGatewayPathCollision(t *testing.T) {
	root := t.TempDir()
	m := Manifest{SchemaVersion: 1, Name: "shop",
		Gateway:  &Gateway{Mode: "managed", Listen: "127.0.0.1:8080", ConfigFrom: ConfigFrom{Type: "file"}, Discovery: "static"},
		Services: map[string]Service{"catalog": {Path: "gateway", Repo: "https://example.org/catalog.git", Branch: "main"}},
	}
	check := func() {
		t.Helper()
		_, err := PreviewPlan(root, m)
		if err == nil || !strings.Contains(err.Error(), "gateway.path") || !strings.Contains(err.Error(), "catalog") {
			t.Fatalf("expected migration instructions for catalog, got %v", err)
		}
	}
	check()
	serviceFixture(t, filepath.Join(root, "gateway"), "catalog", "example.com/catalog")
	check()
	m.Gateway.Path = "edge"
	if _, err := PreviewPlan(root, m); err != nil {
		t.Fatal(err)
	}
}
