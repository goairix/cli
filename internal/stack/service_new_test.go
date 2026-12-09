package stack

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func createFixtureCandidate(_ context.Context, dir *os.Root, p scaffold.Project) error {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	files, err := pack.Render(p)
	if err != nil {
		return err
	}
	for _, name := range []string{".goairix.yaml", "go.mod", "main.go", "configs/config.yaml"} {
		if err := dir.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		if err := dir.WriteFile(name, files[name].Data, 0644); err != nil {
			return err
		}
	}
	return dir.Mkdir(".git", 0700)
}

func TestStackServiceNewDefaultDirectory(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "dao")
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: dao\n")
	writeTestFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	// The old sibling path may already belong to an unrelated repository.
	writeTestFile(t, filepath.Join(base, "passport", "notes"), "keep")
	c := serviceCreator{generate: createFixtureCandidate}
	run := func(dry bool) error {
		return c.run(t.Context(), root, "passport", "example.com/passport", "", []string{"http"}, dry)
	}
	before := snapshotService(t, base)
	if err := run(true); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, snapshotService(t, base)) {
		t.Fatal("preview changed files")
	}
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	m, err := Load(root)
	if err != nil || m.Services["passport"].Path != "passport" {
		t.Fatalf("registered services = %v, error = %v", m.Services, err)
	}
	if _, err := BuildPlan(root, m); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "passport", "notes"), "user edit")
	before = snapshotService(t, base)
	if err := run(false); err == nil {
		t.Fatal("re-created existing service")
	}
	if err := AddService(t.Context(), root, "passport", "", false); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, snapshotService(t, base)) {
		t.Fatal("repeated command changed existing files")
	}
}

func TestStackServiceNewProtectsStackDirectories(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: dao\n")
	writeTestFile(t, filepath.Join(root, "existing", "go.mod"), "module example.com/existing\n")
	for _, dir := range []string{".goairix", ".git", ".agents/skills", "local"} {
		writeTestFile(t, filepath.Join(root, dir, "notes"), "keep")
	}
	for _, target := range []string{".", "..", ".goairix/service", ".go/service", ".git/service", ".agents/skills/greeter", "local/service", "existing/service", "goairix.stack.lock"} {
		if err := NewService(t.Context(), root, "passport", "example.com/passport", target, []string{"http"}, true); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
}

func TestStackServiceNewRecovery(t *testing.T) {
	fresh := func(t *testing.T) (string, string) {
		base := t.TempDir()
		root := filepath.Join(base, "stack")
		writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: test-dev\n")
		return root, filepath.Join(base, "store project")
	}
	for _, stage := range []string{"prepared", "published", "registered", "unmarked"} {
		t.Run(stage, func(t *testing.T) {
			root, path := fresh(t)
			stop := errors.New("interrupt")
			c := serviceCreator{generate: createFixtureCandidate, checkpoint: func(s string) error {
				if s == stage {
					return stop
				}
				return nil
			}}
			run := func(dry bool) error {
				return c.run(t.Context(), root, "store", "example.com/store", path, []string{"http"}, dry)
			}
			if err := run(false); !errors.Is(err, stop) {
				t.Fatalf("interruption = %v", err)
			}
			if stage != "prepared" {
				writeTestFile(t, filepath.Join(path, "local"), "user edit")
			}
			c.checkpoint = nil
			before := snapshotService(t, filepath.Dir(root))
			action, err := PreviewNewService(t.Context(), root, "store", "example.com/store", path, []string{"http"}, nil)
			want := map[string]string{"prepared": "Publish", "published": "Register", "registered": "Clean", "unmarked": "Clean"}
			parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(path))
			if resolveErr != nil {
				t.Fatal(resolveErr)
			}
			wantPath := filepath.Join(parent, filepath.Base(path))
			if err != nil || !strings.Contains(action.En, want[stage]) || !strings.Contains(action.En, wantPath) {
				t.Fatalf("recovery preview = %v, %v; want %q and %q", action, err, want[stage], wantPath)
			}
			if err := run(true); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(before, snapshotService(t, filepath.Dir(root))) {
				t.Fatal("recovery preview mutated state")
			}
			if err := run(false); err != nil {
				t.Fatal(err)
			}
			m, err := Load(root)
			if err != nil || m.Services["store"].Path != "../store project" {
				t.Fatalf("missing registration %v %v", m, err)
			}
			if _, err := os.Lstat(filepath.Join(path, ".git", "goairix-stack-operation")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("marker: %v", err)
			}
			if stage != "prepared" {
				b, err := os.ReadFile(filepath.Join(path, "local"))
				if err != nil || string(b) != "user edit" {
					t.Fatalf("user edit: %q %v", b, err)
				}
			}
		})
	}
	t.Run("KeepConfirmedBindings", func(t *testing.T) {
		root, target := fresh(t)
		writeTestFile(t, filepath.Join(root, ManifestFile), `schemaVersion: 1
name: test-dev
backends: {etcd: {driver: etcd, mode: managed, members: 1}}
configCenter: {backend: etcd, keyPrefix: /dev/config}
gateway: {mode: managed, listen: '127.0.0.1:8080', discovery: static, routesFrom: {type: file}}
`)
		stop := errors.New("interrupt after publish")
		prompts := 0
		c := serviceCreator{
			generate: createFixtureCandidate,
			choose: func(a ServiceAttachment) (Service, error) {
				prompts++
				s := a.Binding
				if s.ConfigKey != "/dev/config/store" || s.HTTP == nil || s.HTTP.Route.Prefix != "/api/store" {
					t.Fatalf("unexpected defaults: %+v", s)
				}
				s.ConfigKey = ""
				s.HTTP.Route = &Route{Prefix: "/shop"}
				return s, nil
			},
			checkpoint: func(stage string) error {
				if stage == "published" {
					return stop
				}
				return nil
			},
		}
		run := func(dry bool) error {
			return c.run(t.Context(), root, "store", "example.com/store", target, []string{"http", "config-center"}, dry)
		}
		if err := run(false); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		c.checkpoint = nil
		if err := run(true); err != nil {
			t.Fatal(err)
		}
		if err := run(false); err != nil {
			t.Fatal(err)
		}
		m, err := Load(root)
		if err != nil {
			t.Fatal(err)
		}
		s := m.Services["store"]
		if prompts != 1 || s.ConfigKey != "" || s.HTTP == nil || s.HTTP.Route == nil || *s.HTTP.Route != (Route{Prefix: "/shop"}) {
			t.Fatalf("recovery changed selected bindings: prompts=%d, entry=%+v", prompts, s)
		}
	})
	t.Run("StackChangesDuringSelection", func(t *testing.T) {
		root, target := fresh(t)
		const changed = "schemaVersion: 1\nname: test-dev\ngateway: {mode: managed, listen: '127.0.0.1:8080', discovery: static, routesFrom: {type: file}}\n"
		c := serviceCreator{
			generate: func(context.Context, *os.Root, scaffold.Project) error {
				t.Fatal("generated with unconfirmed stack settings")
				return nil
			},
			choose: func(a ServiceAttachment) (Service, error) {
				writeTestFile(t, filepath.Join(root, ManifestFile), changed)
				return a.Binding, nil
			},
		}
		err := c.run(t.Context(), root, "store", "example.org/store", target, []string{"http"}, false)
		if err == nil || !strings.Contains(err.Error(), "changed since preview") {
			t.Fatalf("unexpected result: %v", err)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
			t.Fatal("stale selection wrote stack state")
		}
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stale selection created a service")
		}
	})
	t.Run("InheritedRouteConflictBeforeGeneration", func(t *testing.T) {
		root, target := fresh(t)
		serviceFixture(t, filepath.Join(filepath.Dir(root), "other"), "other", "example.org/other")
		writeTestFile(t, filepath.Join(root, ManifestFile), `schemaVersion: 1
name: test-dev
gateway: {mode: managed, listen: '127.0.0.1:8080', discovery: static, routesFrom: {type: file}}
services: {other: {path: ../other, http: {route: {prefix: /api/store}}}}
`)
		before := snapshotService(t, filepath.Dir(root))
		c := serviceCreator{generate: func(context.Context, *os.Root, scaffold.Project) error {
			t.Fatal("started generation despite route conflict")
			return nil
		}}
		for _, dry := range []bool{true, false} {
			if err := c.run(t.Context(), root, "store", "example.org/store", target, []string{"http"}, dry); err == nil || !strings.Contains(err.Error(), "HTTP route conflict") {
				t.Fatalf("expected inherited route conflict, got %v", err)
			}
		}
		if !maps.Equal(before, snapshotService(t, filepath.Dir(root))) {
			t.Fatal("route conflict changed filesystem")
		}
	})

	for _, copyMarker := range []bool{true, false} {
		root, path := fresh(t)
		stop := errors.New("interrupt")
		c := serviceCreator{generate: createFixtureCandidate, checkpoint: func(s string) error {
			if s == "published" {
				return stop
			}
			return nil
		}}
		run := func() error {
			return c.run(t.Context(), root, "store", "example.com/store", path, []string{"http"}, false)
		}
		if err := run(); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		original := path + ".original"
		if err := os.Rename(path, original); err != nil {
			t.Fatal(err)
		}
		serviceFixture(t, path, "store", "example.com/store")
		if copyMarker {
			b, err := os.ReadFile(filepath.Join(original, ".git/goairix-stack-operation"))
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(path, ".git/goairix-stack-operation"), string(b))
		}
		before := snapshotService(t, path)
		if err := run(); err == nil {
			t.Fatal("adopted replacement")
		}
		if !maps.Equal(before, snapshotService(t, path)) {
			t.Fatal("modified replacement")
		}
		m, _ := Load(root)
		if len(m.Services) != 0 {
			t.Fatal("registered replacement")
		}
	}
	t.Run("ConflictBeforeGeneration", func(t *testing.T) {
		root, path := fresh(t)
		other := filepath.Join(filepath.Dir(path), "existing")
		serviceFixture(t, other, "other", "example.com/other")
		if err := AddService(t.Context(), root, other, "", false); err != nil {
			t.Fatal(err)
		}
		before := snapshotService(t, filepath.Dir(root))
		c := serviceCreator{generate: func(context.Context, *os.Root, scaffold.Project) error { t.Fatal("generator called"); return nil }}
		for _, tc := range [][]string{{"other", "example.com/store"}, {"store", "example.com/other"}} {
			for _, dry := range []bool{true, false} {
				if err := c.run(t.Context(), root, tc[0], tc[1], path, []string{"http"}, dry); err == nil {
					t.Fatal("conflict accepted")
				}
			}
		}
		if !maps.Equal(before, snapshotService(t, filepath.Dir(root))) {
			t.Fatal("conflict wrote files")
		}
	})
	t.Run("ParentReplacedDuringBuild", func(t *testing.T) {
		root, path := fresh(t)
		parent := filepath.Join(filepath.Dir(path), "repos")
		if err := os.Mkdir(parent, 0755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(parent, "store")
		buildFailure := errors.New("build failed")
		writeTestFile(t, filepath.Join(parent, "notes"), "user file")
		replaced := snapshotService(t, parent)
		c := serviceCreator{generate: func(ctx context.Context, dir *os.Root, p scaffold.Project) error {
			entries, err := os.ReadDir(parent)
			if err != nil || len(entries) != 2 || !strings.HasPrefix(entries[0].Name(), ".goairix-new-") {
				t.Fatalf("candidate %v %v", entries, err)
			}
			err = os.Rename(parent, parent+".moved")
			if runtime.GOOS == "windows" {
				if err == nil {
					t.Fatal("renamed pinned parent")
				}
				return buildFailure
			}
			if err != nil {
				t.Fatal(err)
			}
			bait := filepath.Join(parent, entries[0].Name())
			writeTestFile(t, filepath.Join(bait, ".git", "HEAD"), "user repo")
			writeTestFile(t, filepath.Join(bait, "private"), "untracked")
			replaced = snapshotService(t, parent)
			if err := dir.WriteFile("generated", []byte("during build"), 0644); err != nil {
				t.Fatal(err)
			}
			return buildFailure
		}}
		if err := c.run(t.Context(), root, "store", "example.com/store", target, []string{"http"}, false); !errors.Is(err, buildFailure) {
			t.Fatalf("expected build failure: %v", err)
		}
		if !maps.Equal(replaced, snapshotService(t, parent)) {
			t.Fatal("build touched replacement parent")
		}
	})
	t.Run("OccupiedAtPublish", func(t *testing.T) {
		root, path := fresh(t)
		c := serviceCreator{generate: createFixtureCandidate, checkpoint: func(s string) error {
			if s == "prepared" {
				writeTestFile(t, filepath.Join(path, "user"), "occupied")
			}
			return nil
		}}
		if err := c.run(t.Context(), root, "store", "example.com/store", path, []string{"http"}, false); err == nil {
			t.Fatal("replaced occupied target")
		}
		b, err := os.ReadFile(filepath.Join(path, "user"))
		if err != nil || !bytes.Equal(b, []byte("occupied")) {
			t.Fatal("lost original target")
		}
	})
}

func TestScaffoldCandidatePinned(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "candidate")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = parent.Close() }()
	candidate, err := parent.OpenRoot("candidate")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = candidate.Close() }()
	if err := os.Rename(old, old+".original"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(old, ".git", "HEAD"), "user repo")
	before := snapshotService(t, old)
	pack, _ := scaffold.EmbeddedPack()
	p, err := scaffold.NewProject(pack, "test", "example.com/test", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	// Fail the first tool after recording where its actual working directory is.
	bin := t.TempDir()
	tool := filepath.Join(bin, "go")
	writeTestFile(t, tool, "#!/bin/sh\necho checkpoint > .child-workdir\nexit 1\n")
	if err := os.Chmod(tool, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := scaffold.GenerateCandidate(t.Context(), candidate, p, ""); err == nil {
		t.Fatal("expected build failure")
	}
	if !maps.Equal(before, snapshotService(t, old)) {
		t.Fatal("generation wrote to a replacement")
	}
	b, err := os.ReadFile(filepath.Join(old+".original", ".child-workdir"))
	if err != nil || strings.TrimSpace(string(b)) != "checkpoint" {
		t.Fatalf("child working directory %v %q", err, b)
	}
}

func TestStackServiceNewRecoveryDamagedMarker(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	path := filepath.Join(base, "store")
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: test-dev\n")
	stop := errors.New("interrupt")
	c := serviceCreator{generate: createFixtureCandidate, checkpoint: func(s string) error {
		if s == "prepared" {
			return stop
		}
		return nil
	}}
	run := func(dry bool) error {
		return c.run(t.Context(), root, "store", "example.com/store", path, []string{"http"}, dry)
	}
	if err := run(false); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	candidates, err := filepath.Glob(filepath.Join(base, ".goairix-new-*"))
	if err != nil || len(candidates) != 1 {
		t.Fatal(candidates, err)
	}
	marker := filepath.Join(candidates[0], ".git", operationMarker)
	writeTestFile(t, marker, "different")
	before := snapshotService(t, base)
	for _, dry := range []bool{true, false} {
		if err := run(dry); err == nil {
			t.Errorf("accepted wrong marker, dry=%v", dry)
		}
	}
	if !maps.Equal(before, snapshotService(t, base)) {
		t.Fatal("changed interrupted candidate")
	}
}

func TestNewServiceIgnoredByStackGit(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: dao\n")
	const existing = "# team rules\nlogs/\n!/passport/"
	writeTestFile(t, filepath.Join(root, ".gitignore"), existing)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	stop := errors.New("interrupt after registration")
	generate := func(ctx context.Context, dir *os.Root, p scaffold.Project) error {
		if err := createFixtureCandidate(ctx, dir, p); err != nil {
			return err
		}
		return exec.CommandContext(ctx, "git", "-C", dir.Name(), "init", "-q").Run()
	}
	c := serviceCreator{generate: generate, checkpoint: func(stage string) error {
		if stage == "registered" {
			return stop
		}
		return nil
	}}
	run := func(dry bool) error {
		return c.run(t.Context(), root, "passport", "example.com/passport", "", []string{"http"}, dry)
	}
	before := snapshotService(t, root)
	if err := run(true); err != nil || !maps.Equal(before, snapshotService(t, root)) {
		t.Fatalf("preview changed stack: %v", err)
	}
	if err := run(false); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	// A previous CLI may have registered the service without writing its ignore rule.
	writeTestFile(t, filepath.Join(root, ".gitignore"), existing)
	c.checkpoint = nil
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	if got := git("check-ignore", "passport/main.go"); !strings.Contains(got, "passport/main.go") {
		t.Fatal(got)
	}
	if got := git("add", "--dry-run", "."); strings.Contains(got, "passport") {
		t.Fatal("parent Git tried to stage child:", got)
	}
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil || string(data) != existing+"\n/passport/\n" {
		t.Fatalf("unexpected ignore rules after recovery: %q %v", data, err)
	}
}
