package scaffold

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	target := filepath.Join(parent, project.Name)
	if _, err = os.Lstat(target); err == nil {
		return fmt.Errorf("target already exists: %s", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	files, err := pack.Render(project)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".goairix-new-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for path, file := range files {
		if err = writePackFile(dir, path, file); err != nil {
			return err
		}
	}
	if err = pack.prepare(ctx, dir); err != nil {
		return err
	}
	if _, ok := files["api/go.mod"]; ok {
		if err := runChild(ctx, filepath.Join(dir, "api"), "go", "build", "-mod=readonly", "./..."); err != nil {
			return err
		}
	}
	if err = runChild(ctx, dir, "go", "build", "./..."); err != nil {
		return err
	}
	if err = runChild(ctx, dir, "git", "init", "-b", "main"); err != nil {
		return err
	}
	if err = runChild(ctx, dir, "./scripts/install-hooks.sh"); err != nil {
		return err
	}
	if err = os.Chmod(dir, 0755); err != nil {
		return err
	}
	return publish(dir, target)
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
func (p *Pack) prepare(ctx context.Context, dir string) error {
	if p.Format < 3 {
		return runChild(ctx, dir, "./scripts/tools/generate.sh")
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
		if err := writePackFile(toolDir, f.Target, File{data, f.Mode}); err != nil {
			return err
		}
	}
	return runChild(ctx, dir, filepath.Join(toolDir, "generate.sh"))
}

func runChild(ctx context.Context, dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// Remove inherited repository overrides before initializing the child's own .git.
	cmd.Env = cmd.Environ()
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_ALTERNATE_OBJECT_DIRECTORIES"} {
		prefix := key + "="
		cmd.Env = slices.DeleteFunc(cmd.Env, func(env string) bool { return strings.HasPrefix(env, prefix) })
	}
	cmd.Env = append(cmd.Env, "GOWORK=off", "GOTOOLCHAIN=auto")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %w\n%s", name, args, err, out)
	}
	return nil
}
