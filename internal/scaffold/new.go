package scaffold

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// NewProject resolves user choices and pins the archive used to render them.
func NewProject(pack *Pack, name, module string, choices []string) (Project, error) {
	p := Project{SchemaVersion: 1, CLIVersion: Version, Template: pack.Lock, Name: name, Module: module}
	if err := p.Validate(); err != nil {
		return Project{}, err
	}
	var err error
	p.Components, err = pack.Catalog.Resolve(nil, choices)
	return p, err
}

// Create publishes the fully initialized project only if the target is still absent.
func Create(ctx context.Context, parent string, project Project) error {
	pack, err := EmbeddedPack()
	if err != nil {
		return err
	}
	project, err = NewProject(pack, project.Name, project.Module, project.Components)
	if err != nil {
		return err
	}
	r, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if _, err = r.Lstat(project.Name); err == nil {
		return locale.Errorf("target already exists: %s", "目标已存在：%s", filepath.Join(parent, project.Name))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	name := ".goairix-new-" + rand.Text()
	if err = r.Mkdir(name, 0700); err != nil {
		return err
	}
	dir, err := r.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	work := func() error {
		if err := generate(ctx, dir, pack, project, ""); err != nil {
			return err
		}
		info, err := r.Stat(".")
		if err != nil {
			return err
		}
		now, err := os.Stat(parent)
		if err != nil {
			return err
		}
		if !os.SameFile(info, now) {
			return fmt.Errorf("project parent changed: %s", parent)
		}
		return PublishCandidate(r, dir, name, project.Name)
	}
	if err = work(); err != nil {
		return errors.Join(err, RemoveCandidate(r, dir, name))
	}
	return nil
}

// GenerateCandidate runs the normal generation pipeline in an empty, open directory.
func GenerateCandidate(ctx context.Context, dir *os.Root, project Project, goRoot string) error {
	pack, err := EmbeddedPack()
	if err != nil {
		return err
	}
	return generate(ctx, dir, pack, project, goSDK(goRoot))
}

func generate(ctx context.Context, dir *os.Root, pack *Pack, project Project, sdk goSDK) error {
	list, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	if len(list) != 0 {
		return errors.New("candidate directory must be empty")
	}
	files, err := pack.Render(project)
	if err != nil {
		return err
	}
	for path, file := range files {
		if err := dir.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := dir.WriteFile(path, file.Data, file.Mode.Perm()); err != nil {
			return err
		}
		if err := dir.Chmod(path, file.Mode.Perm()); err != nil {
			return err
		}
	}
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cwd, err := anchoredPath(f)
	if err != nil {
		return err
	}
	if err := InstallSkill(dir); err != nil {
		return err
	}
	if err := pack.prepare(ctx, cwd, sdk); err != nil {
		return err
	}
	if _, ok := files["api/go.mod"]; ok {
		if err := sdk.run(ctx, filepath.Join(cwd, "api"), "go", "build", "-mod=readonly", "./..."); err != nil {
			return err
		}
	}
	if err := sdk.run(ctx, cwd, "go", "build", "./..."); err != nil {
		return err
	}
	if err := sdk.run(ctx, cwd, "git", "init", "-b", "main"); err != nil {
		return err
	}
	if err := sdk.run(ctx, cwd, "./scripts/install-hooks.sh"); err != nil {
		return err
	}
	return f.Chmod(0755)
}

func verifyEntry(parent, dir *os.Root, name string) error {
	if filepath.Base(name) != name || !filepath.IsLocal(name) || name == "." {
		return fmt.Errorf("invalid directory name %q", name)
	}
	entry, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	info, err := dir.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(entry, info) {
		return fmt.Errorf("candidate directory %s changed; inspect it before retrying", name)
	}
	return nil
}

// RemoveCandidate only removes contents through the held directory, even if an ancestor moves.
func RemoveCandidate(parent, dir *os.Root, name string) error {
	if err := verifyEntry(parent, dir, name); err != nil {
		return err
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := dir.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	if err := verifyEntry(parent, dir, name); err != nil {
		return err
	}
	return parent.Remove(name)
}

// PublishCandidate cannot replace an existing entry, including an empty directory.
func PublishCandidate(parent, dir *os.Root, name, target string) error {
	if filepath.Base(target) != target || !filepath.IsLocal(target) || target == "." {
		return fmt.Errorf("invalid destination %q", target)
	}
	if err := verifyEntry(parent, dir, name); err != nil {
		return err
	}
	f, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := publish(f, name, target); err != nil {
		return err
	}
	return f.Sync()
}

func writePackFile(dir, path string, file File) error {
	name := filepath.Join(dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(name, file.Data, file.Mode.Perm()); err != nil {
		return err
	}
	return os.Chmod(name, file.Mode.Perm())
}

// prepare runs the generator from the project's verified pack, in the candidate's working directory.
func (p *Pack) prepare(ctx context.Context, dir string, sdk goSDK) error {
	if p.Format < 3 {
		return sdk.run(ctx, dir, "./scripts/tools/generate.sh")
	}
	toolDir, err := os.MkdirTemp("", "goairix-tools-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(toolDir) }()
	for _, f := range p.Files {
		if !strings.HasPrefix(f.Source, "tooling/") {
			continue
		}
		data, err := fs.ReadFile(p.FS, f.Source)
		if err != nil {
			return err
		}
		if p.Lock.SHA256 == legacy030Digest && f.Source == "tooling/generate.sh" {
			// GNU find treats the braces in the legacy gofmt rule as a second file placeholder.
			data = bytes.Replace(data, []byte("'interface{} -> any'"), []byte("'interface{ } -> any'"), 1)
		}
		if err := writePackFile(toolDir, f.Target, File{data, f.Mode}); err != nil {
			return err
		}
	}
	return sdk.run(ctx, dir, filepath.Join(toolDir, "generate.sh"))
}

func runChild(ctx context.Context, dir, name string, args ...string) error {
	return goSDK("").run(ctx, dir, name, args...)
}

// goSDK scopes the selected toolchain and its nested tools to generator subprocesses.
type goSDK string

func (sdk goSDK) run(ctx context.Context, dir, name string, args ...string) error {
	if sdk != "" && name == "go" {
		// os/exec resolves the executable before applying cmd.Env.
		name = filepath.Join(string(sdk), "bin", "go")
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// Let the child derive PWD from its actual working directory (volfs paths are not shell paths).
	// Inherited repository overrides must not redirect Git into another repository.
	cmd.Env = cmd.Environ()
	for _, key := range []string{"PWD", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_ALTERNATE_OBJECT_DIRECTORIES"} {
		prefix := key + "="
		cmd.Env = slices.DeleteFunc(cmd.Env, func(env string) bool { return strings.HasPrefix(env, prefix) })
	}
	cmd.Env = append(cmd.Env, "GOWORK=off")
	if sdk == "" {
		cmd.Env = append(cmd.Env, "GOTOOLCHAIN=auto")
	} else {
		cmd.Env = append(cmd.Env, "GOROOT="+string(sdk), "GOTOOLCHAIN=local",
			"PATH="+filepath.Join(string(sdk), "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %w\n%s", name, args, err, out)
	}
	return nil
}
