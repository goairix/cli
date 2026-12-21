package scaffold

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	dbOverride := project.Database
	project, err = NewProject(pack, project.Name, project.Module, project.Components)
	if err != nil {
		return err
	}
	project.Database = dbOverride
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
		if err := CheckDirectoryPath(r, parent); err != nil {
			return err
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
	f, cwd, err := openWorkingDir(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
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
	if err := sdk.script(ctx, cwd, "./scripts/install-hooks.sh"); err != nil {
		return err
	}
	if err := writeLocalToolchain(dir, cwd, sdk); err != nil {
		return err
	}
	createInitialCommit(ctx, cwd, sdk, project)
	return f.Chmod(0755)
}

// createInitialCommit stages the scaffolded baseline and creates the first commit
// when a Git author/committer identity is available. Missing Git identity (such as
// headless CI containers) or commit environment issues (e.g. GPG agent) never abort
// project creation; the index is reset cleanly if commit fails.
func createInitialCommit(ctx context.Context, cwd string, sdk goSDK, project Project) {
	if sdk.run(ctx, cwd, "git", "-c", "user.useConfigOnly=true", "var", "GIT_AUTHOR_IDENT") != nil ||
		sdk.run(ctx, cwd, "git", "-c", "user.useConfigOnly=true", "var", "GIT_COMMITTER_IDENT") != nil {
		return
	}
	if err := sdk.run(ctx, cwd, "git", "add", "-A"); err != nil {
		return
	}
	msg := fmt.Sprintf("chore(init): initialize %s service", project.Name)
	if err := sdk.run(ctx, cwd, "git", "-c", "commit.gpgsign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "commit", "--no-verify", "-q", "-m", msg); err != nil {
		_ = sdk.run(ctx, cwd, "git", "reset", "-q")
	}
}

const localToolchainFile = ".goairix.local.mk"

// writeLocalToolchain records the machine-specific Go SDK chosen during stack service creation
// so subsequent make commands reuse it without modifying global Go defaults or committing host paths.
func writeLocalToolchain(dir *os.Root, cwd string, sdk goSDK) error {
	if sdk == "" {
		return nil
	}
	root := filepath.Clean(string(sdk))
	value := filepath.ToSlash(root)
	// Prefer a relocatable stack-relative expression when using the stack's private .go/ SDK.
	if rel, err := filepath.Rel(cwd, root); err == nil {
		slashRel := filepath.ToSlash(rel)
		if strings.HasPrefix(slashRel, "../.go/") {
			value = "$(CURDIR)/" + slashRel
		}
	}
	content := "# Generated by goairix for this machine. Do not commit.\nGO_ROOT := " + value + "\n"
	return dir.WriteFile(localToolchainFile, []byte(content), 0600)
}

// CheckDirectoryPath verifies that the current path still refers to the held directory.
func CheckDirectoryPath(dir *os.Root, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return checkDirectoryHandle(f, dir)
}

func checkDirectoryHandle(f *os.File, dir *os.Root) error {
	expected, err := dir.Stat(".")
	if err != nil {
		return err
	}
	current, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(expected, current) {
		return fmt.Errorf("directory identity changed: %s", f.Name())
	}
	return nil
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
	return finishCandidate(parent, dir, name, "")
}

// PublishCandidate cannot replace an existing entry, including an empty directory.
func PublishCandidate(parent, dir *os.Root, name, target string) error {
	if filepath.Base(target) != target || !filepath.IsLocal(target) || target == "." {
		return fmt.Errorf("invalid destination %q", target)
	}
	if err := verifyEntry(parent, dir, name); err != nil {
		return err
	}
	return finishCandidate(parent, dir, name, target)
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
		return sdk.script(ctx, dir, "./scripts/tools/generate.sh")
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
		if f.Target == "resolve.sh" {
			data, err = compatibleResolver(data)
			if err != nil {
				return err
			}
		}
		if err := writePackFile(toolDir, f.Target, File{data, f.Mode}); err != nil {
			return err
		}
	}
	return sdk.script(ctx, dir, filepath.Join(toolDir, "generate.sh"))
}

// Released resolvers share the same lock format but build extensionless Windows executables.
func compatibleResolver(data []byte) ([]byte, error) {
	if runtime.GOOS == "windows" {
		switch fmt.Sprintf("%x", sha256.Sum256(data)) {
		case "48f690d78a8d3b901dc208002a78332a90dd6dc44fbe360cd91a837394c5685f",
			"58c1efe6950ee32585a6c2adc3a68ed502894021416b0af6dad4c3e8b51f638e":
			return templateFiles.ReadFile("templates/tooling/resolve.sh")
		}
	}
	return data, nil
}

func runChild(ctx context.Context, dir, name string, args ...string) error {
	return goSDK("").run(ctx, dir, name, args...)
}

// goSDK scopes the selected toolchain and its nested tools to generator subprocesses.
type goSDK string

func (sdk goSDK) script(ctx context.Context, dir, script string) error {
	if runtime.GOOS != "windows" {
		return sdk.run(ctx, dir, script)
	}
	// Git reports its own installation path even when git.exe is a package-manager shim.
	out, err := exec.CommandContext(ctx, "git", "--exec-path").Output()
	if err != nil {
		return fmt.Errorf("locate Git for Windows: %w", err)
	}
	gitCore := strings.TrimSpace(string(out)) // <install>/mingw64/libexec/git-core
	if !filepath.IsAbs(gitCore) {
		return fmt.Errorf("expected an absolute Git for Windows exec path, got %q", gitCore)
	}
	shell := filepath.Join(gitCore, "..", "..", "..", "bin", "sh.exe")
	return sdk.run(ctx, dir, shell, filepath.ToSlash(script))
}

func (sdk goSDK) run(ctx context.Context, dir, name string, args ...string) error {
	if sdk != "" && name == "go" {
		// os/exec resolves the executable before applying cmd.Env.
		if runtime.GOOS == "windows" {
			name = "go.exe"
		}
		name = filepath.Join(string(sdk), "bin", name)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// Let the child derive PWD from its actual working directory (volfs paths are not shell paths).
	// Inherited repository overrides must not redirect Git into another repository.
	cmd.Env = cmd.Environ()
	for _, key := range []string{"PWD", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_ALTERNATE_OBJECT_DIRECTORIES"} {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(env string) bool {
			name, _, _ := strings.Cut(env, "=")
			return name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)
		})
	}
	cmd.Env = append(cmd.Env, "GOWORK=off")
	cmd.Env = ApplyContextProxyEnv(ctx, cmd.Env)
	cmd.Env = ApplyGoProxyEnv(ctx, cmd.Env)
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
