package integration

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func runAt(t *testing.T, root, command string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), command, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=auto", "GIT_AUTHOR_NAME=Fixture", "GIT_COMMITTER_NAME=Fixture", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_EMAIL=test@example.org")
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s%s", command, args, err, b, diagnostic.String())
	}
	return string(b)
}

func TestNewPublishesOnce(t *testing.T) {
	parent := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "greeter-api", "corp.example/platform/greeter/v2", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, p.Name)
	if err = os.Symlink(t.TempDir(), target); err != nil {
		t.Fatal(err)
	}
	if err = scaffold.Create(t.Context(), parent, p); err == nil {
		t.Fatal("replaced symlink")
	}
	if err = os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err = scaffold.Create(t.Context(), parent, p); err == nil {
		t.Fatal("replaced existing empty directory")
	}
	if err = os.Remove(target); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var errs [2]error
	for i := range errs {
		wg.Go(func() { errs[i] = scaffold.Create(t.Context(), parent, p) })
	}
	wg.Wait()
	winners := 0
	for _, err := range errs {
		if err == nil {
			winners++
		} else if !errors.Is(err, fs.ErrExist) && !strings.Contains(err.Error(), "already exists") {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d winners: %v", winners, errs)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging files remain: %v %v", entries, err)
	}
	if got := runAt(t, target, "git", "config", "--local", "core.hooksPath"); strings.TrimSpace(got) != "scripts/hooks" {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(target, ".agents/skills/goairix-cli/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "relocated")
	if err = os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	runAt(t, moved, "go", "test", "./...")
	checkHooks := func(repo string) {
		t.Helper()
		f := filepath.Join(repo, "format.go")
		if err := os.WriteFile(f, []byte("package main\nfunc Formatting( ) {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runAt(t, repo, "git", "add", ".")
		runAt(t, repo, "git", "commit", "-m", "test(hello): exercise formatting hooks")
		blob := runAt(t, repo, "git", "show", "HEAD:format.go")
		if !strings.Contains(blob, "func Formatting()") {
			t.Fatal(blob)
		}
		head := runAt(t, repo, "git", "rev-parse", "HEAD")
		cmd := exec.CommandContext(t.Context(), "git", "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "invalid")
		cmd.Dir = repo
		if b, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(b, []byte("Invalid commit")) {
			t.Fatalf("illegal commit: %v %s", err, b)
		}
		if head != runAt(t, repo, "git", "rev-parse", "HEAD") {
			t.Fatal("invalid message moved HEAD")
		}
	}
	initDeveloperTools(t, moved)
	checkHooks(moved)
	clone := filepath.Join(parent, "clone")
	runAt(t, parent, "git", "clone", "--quiet", moved, clone)
	runAt(t, clone, "make", "install-hooks")
	// Use a different source function so formatting creates another staged change.
	if err = os.Remove(filepath.Join(clone, "format.go")); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(clone, "README.md"), filepath.Join(clone, "GUIDE.md")); err != nil {
		t.Fatal(err)
	}
	checkHooks(clone)
}

func TestComponentMatrix(t *testing.T) {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{"health", "http", "grpc-server", "http,grpc-client", "grpc-server,registry", "http,grpc-client,registry", "websocket", "mq", "mq,observability", "gateway", "gateway,observability", "http,database", "http,redis", "http,redis,database", "http,storage", "http,storage,redis", "http,config-center", "health,gateway,grpc,registry,websocket,mq,storage,database,redis,config-center,observability"}
	for _, choices := range cases {
		t.Run(choices, func(t *testing.T) {
			p, e := scaffold.NewProject(pack, "api-test", "corp.example/api/v2", strings.Split(choices, ","))
			if e != nil {
				t.Fatal(e)
			}
			root := t.TempDir()
			if e = scaffold.Create(t.Context(), root, p); e != nil {
				t.Fatal(e)
			}
			dir := filepath.Join(root, p.Name)
			runAt(t, dir, "go", "test", "./...")
			mods := strings.Fields(runAt(t, dir, "go", "list", "-m", "-f", `{{if not .Indirect}}{{.Path}}{{end}}`, "all"))
			for component, path := range map[string]string{"mq": "github.com/goairix/mq/v2", "redis": "github.com/redis/go-redis/v9", "database": "gorm.io/gorm", "storage": "github.com/goairix/fs/v2", "observability": "github.com/goairix/observability", "config-center": "github.com/goairix/config/source/etcd", "http": "github.com/gin-gonic/gin"} {
				if p.Has(component) != slices.Contains(mods, path) {
					t.Errorf("%s: direct module %s", component, path)
				}
			}
		})
	}
}
