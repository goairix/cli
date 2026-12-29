package scaffold

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

const recordPath = ".goairix.yaml"
const journalPath = ".goairix-add-journal"

type fileState struct {
	Present bool
	Mode    fs.FileMode
	Data    []byte
}

func (s fileState) equal(o fileState) bool {
	return s.Present == o.Present && diskMode(s.Mode) == diskMode(o.Mode) && bytes.Equal(s.Data, o.Data)
}

// Windows reports regular-file permissions from the read-only attribute alone.
func diskMode(mode fs.FileMode) fs.FileMode {
	if runtime.GOOS == "windows" {
		if mode&0200 != 0 {
			return 0666
		}
		return 0444
	}
	return mode
}

type replacement struct {
	Path          string
	Before, After fileState
}

// ChangeSet describes an add operation against one snapshot of the project.
type ChangeSet struct {
	Requested, Added, ConfigKeys []string
	Notes                        []locale.Message
	Regenerated, PossiblyRemoved []string
	root                         string
	modulePaths                  []string
	apiModule                    bool
	pack                         *Pack
	files                        map[string]replacement
	inputs                       map[string]fingerprint
	tools                        map[string]File
}

func (c ChangeSet) Paths() []string { return slices.Sorted(maps.Keys(c.files)) }

// Plan and journal names use slash-separated paths even on Windows.
func projectFilePath(name string) bool {
	if name == "." {
		return false
	}
	_, err := filepath.Localize(name)
	return err == nil
}

// Reject links in every component, even a dangling link at the intended destination.
func readState(root *os.Root, name string) (fileState, error) {
	if !projectFilePath(name) {
		return fileState{}, fmt.Errorf("invalid project path %q", name)
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			return fileState{}, nil
		}
		if err != nil {
			return fileState{}, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fileState{}, fmt.Errorf("%s: symbolic link", prefix)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return fileState{}, fmt.Errorf("%s: expected directory", prefix)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fileState{}, fmt.Errorf("%s: expected a regular file", name)
		}
		b, err := root.ReadFile(name)
		if err != nil {
			return fileState{}, err
		}
		return fileState{true, info.Mode().Perm(), b}, nil
	}
	return fileState{}, nil
}

// ReadProject verifies the local project record and its Go module without fetching a pack.
func ReadProject(root *os.Root) (Project, error) {
	var p Project
	f, err := readState(root, recordPath)
	if err != nil {
		return p, err
	}
	if !f.Present {
		return p, locale.Errorf("%s is missing: add requires a project created by goairix new", "缺少 %s，请在 goairix new 创建的项目中运行", recordPath)
	}
	if err := yaml.Unmarshal(f.Data, &p); err != nil {
		return p, fmt.Errorf("%s: invalid project record", recordPath)
	}
	if p.SchemaVersion != 1 {
		return p, fmt.Errorf("%s: unsupported schema_version %d", recordPath, p.SchemaVersion)
	}
	if p.CLIVersion == "" {
		return p, fmt.Errorf("%s: missing cli_version", recordPath)
	}
	switch strings.TrimSpace(p.Mode) {
	case "", ModeManaged, ModeAdopted:
	default:
		return p, fmt.Errorf("%s: unsupported mode %q", recordPath, p.Mode)
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	if !p.IsAdopted() {
		for _, field := range []struct{ name, val string }{{"version", p.Template.Version}, {"sha256", p.Template.SHA256}, {"app_commit", p.Template.AppCommit}} {
			if field.val == "" {
				return p, fmt.Errorf("%s: missing template.%s", recordPath, field.name)
			}
		}
	}
	mod, err := readState(root, "go.mod")
	if err != nil {
		return p, err
	}
	if !mod.Present || modfile.ModulePath(mod.Data) != p.Module {
		return p, fmt.Errorf("go.mod: module path must match %s", recordPath)
	}
	if p.IsAdopted() && p.Template == (TemplateLock{}) {
		return p, nil
	}
	return p, validateLock(p.Template)
}

// openPlan binds a change set to the same canonical directory used by the writer lock.
func openPlan(root string) (ChangeSet, *os.Root, error) {
	c := ChangeSet{files: map[string]replacement{}}
	abs, err := filepath.Abs(root)
	if err != nil {
		return c, nil, err
	}
	c.root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return c, nil, err
	}
	dir, err := os.OpenRoot(c.root)
	if err != nil {
		return c, nil, err
	}
	_, err = dir.Lstat(journalPath)
	if errors.Is(err, fs.ErrNotExist) {
		return c, dir, nil
	}
	_ = dir.Close()
	if err == nil {
		err = errors.New("unfinished add: rerun the add command without --dry-run to recover")
	}
	return c, nil, err
}

// PlanAdd renders both component sets from the recorded pack before touching the project.
func PlanAdd(ctx context.Context, root string, requested []string) (ChangeSet, error) {
	c, dir, err := openPlan(root)
	if err != nil {
		return c, err
	}
	defer func() { _ = dir.Close() }()
	c.Requested = slices.Clone(requested)
	p, err := ReadProject(dir)
	if err != nil {
		return c, err
	}
	if p.IsAdopted() {
		return c, locale.Errorf(
			"project %s is in adopted mode (mode: adopted) without a locked template baseline; `goairix add` only supports projects created by `goairix new`",
			"项目 %s 为存量纳管模式（mode: adopted），缺少模板基线锁；`goairix add` 仅支持 `goairix new` 创建的标准项目",
			p.Name,
		)
	}
	pack, err := ResolvePack(ctx, p.Template)
	if err != nil {
		return c, err
	}
	components, err := pack.Catalog.Resolve(p.Components, requested)
	if err != nil {
		if embedded, e := EmbeddedPack(); e == nil && embedded.Lock != pack.Lock {
			for _, name := range requested {
				_, existed := pack.Catalog.Components[name]
				if item, ok := embedded.Catalog.Components[name]; ok && !existed && item.Since != "" {
					return c, locale.Errorf("template %s: %w (component %s introduced in %s)", "模板 %s：%w（组件 %s 自 %s 起提供）", p.Template.Version, err, name, item.Since)
				}
				_, aliasExisted := pack.Catalog.Aliases[name]
				if _, ok := embedded.Catalog.Aliases[name]; ok && !aliasExisted {
					return c, locale.Errorf("template %s: %w (alias %s is not available in this locked template)", "模板 %s：%w（别名 %s 在当前锁定的模板版本中不可用）", p.Template.Version, err, name)
				}
			}
		}
		return c, locale.Errorf("template %s: %w", "模板 %s：%w", p.Template.Version, err)
	}
	for _, component := range components {
		if !slices.Contains(p.Components, component) {
			c.Added = append(c.Added, component)
		}
	}
	if len(c.Added) == 0 {
		return c, nil
	}
	originals, err := pack.Render(p)
	if err != nil {
		return c, err
	}
	hadPublication := p.Has("registry") && p.Has("grpc-server")
	installed := p
	p.Components = components
	disableNewPublication := pack.Format >= 2 && !hadPublication && p.Has("registry") && p.Has("grpc-server")
	targets, err := pack.Render(p)
	if err != nil {
		return c, err
	}
	_, c.apiModule = targets["api/go.mod"]
	c.pack = pack
	if pack.Format < 3 {
		c.tools = make(map[string]File)
		for k, f := range targets {
			if strings.HasPrefix(k, "scripts/tools/") {
				c.tools[k] = f
			}
		}
	}
	helloChanged, helloUnavailable := false, false
	for _, core := range []struct{ path, declaration string }{
		{"internal/application/hello/service.go", "Service"},
		{"internal/domain/hello/hello.go", "Repository"},
		{"internal/application/hello/service/hello.go", "HelloApplicationService"},
		{"internal/domain/hello/repository/hello.go", "HelloRepository"},
	} {
		original, exists := originals[core.path]
		if !exists {
			continue
		}
		f, err := readState(dir, core.path)
		if err != nil {
			return c, err
		}
		if !sameTemplateText(f.Data, original.Data) {
			helloChanged = true
			if !declaresType(f.Data, core.declaration) {
				helloUnavailable = true
			}
		}
	}
	var automatic map[string]File
	manualTestSkip := map[string]bool{}
	if helloUnavailable && needsBusinessBinding(originals, targets, p.Module) {
		automatic, err = independentBindings(pack, installed, originals, c.Added)
		if err != nil {
			return c, err
		}
		// Any package whose newly added non-test .go files are all deferred to manual binding
		// (e.g. internal/infrastructure/migration/migration.go) must not receive orphan whitebox tests.
		manualDirs := map[string]bool{}
		keptDirs := map[string]bool{}
		for k, f := range targets {
			if !strings.HasSuffix(k, ".go") || strings.HasSuffix(k, "_test.go") {
				continue
			}
			d := path.Dir(k)
			if _, inOrig := originals[k]; inOrig {
				keptDirs[d] = true
				continue
			}
			if businessBinding(k, f.Data, p.Module) {
				if _, inAuto := automatic[k]; !inAuto {
					manualDirs[d] = true
					continue
				}
			}
			keptDirs[d] = true
		}
		for k := range targets {
			if strings.HasSuffix(k, "_test.go") && manualDirs[path.Dir(k)] && !keptDirs[path.Dir(k)] {
				if _, inAuto := automatic[k]; !inAuto {
					manualTestSkip[k] = true
				}
			}
		}
	}
	if helloChanged {
		c.Notes = append(c.Notes, locale.Message{
			En: "Review your Hello binding in internal/di. Connect the new component to your repository or SayHello use case.",
			Zh: "检查 internal/di 中的 Hello 绑定，将新组件接入仓储或 SayHello 用例。",
		})
	}
	paths := map[string]bool{}
	for k := range originals {
		paths[k] = true
	}
	for k := range targets {
		paths[k] = true
	}
	readmeNote := locale.Message{
		En: "Keep the project README.md and document the added components: " + strings.Join(c.Added, ", ") + ".",
		Zh: "请在项目现有的 README.md 中补充新增组件：" + strings.Join(c.Added, ", ") + "。",
	}
	var conflicts []error
	for _, k := range slices.Sorted(maps.Keys(paths)) {
		if err := ctx.Err(); err != nil {
			return c, err
		}
		before, bok := originals[k]
		after, aok := targets[k]
		if bok == aok && before.Mode == after.Mode && bytes.Equal(before.Data, after.Data) {
			continue
		}
		if privateInput(k) {
			return c, fmt.Errorf("template attempts to modify private project path %s", k)
		}
		if automatic != nil && (businessBinding(k, after.Data, p.Module) || manualTestSkip[k] ||
			strings.HasPrefix(k, "internal/di/") && !strings.HasPrefix(k, "internal/di/provider/") ||
			strings.HasPrefix(k, "cmd/app/") || !c.apiModule && strings.HasPrefix(k, "api/buf")) {
			binding, exists := automatic[k]
			if exists != aok || binding.Mode != after.Mode || !bytes.Equal(binding.Data, after.Data) {
				c.Notes = append(c.Notes, locale.Message{
					En: "Manual application binding: " + k + " (supply your own business port in internal/di).",
					Zh: "需要手动装配 " + k + "，请在 internal/di 中接入自己的业务端口。",
				})
				after, aok = binding, exists
				if bok == aok && before.Mode == after.Mode && bytes.Equal(before.Data, after.Data) {
					continue
				}
			}
		}
		actual, err := readState(dir, k)
		if err != nil {
			conflicts = append(conflicts, err)
			continue
		}
		if k == "README.md" && bok && !actual.Present {
			c.Notes = append(c.Notes, readmeNote)
			continue
		}
		next := fileState{aok, after.Mode.Perm(), after.Data}
		switch {
		case !bok && actual.Present:
			conflicts = append(conflicts, fmt.Errorf("%s: new component file already exists", k))
			continue
		case bok && !actual.Present:
			if !aok {
				continue
			}
			independent, exists := automatic[k]
			manualDI := strings.HasPrefix(k, "internal/di/") && exists && bytes.Equal(independent.Data, before.Data)
			if helloChanged && (helloFile(k) || manualDI) {
				c.Notes = append(c.Notes, locale.Message{
					En: "Bind the new component in place of the removed " + k,
					Zh: "请将新组件绑定到已移除的 " + k + " 所在的位置。",
				})
				continue
			}
			conflicts = append(conflicts, fmt.Errorf("%s: locally removed; component needs this file", k))
			continue
		case bok && !aok:
			if !sameTemplateText(actual.Data, before.Data) {
				conflicts = append(conflicts, fmt.Errorf("%s: locally edited file would be removed", k))
				continue
			}
		case aok:
			if bok || strings.HasPrefix(k, "configs/") && path.Ext(k) == ".yaml" {
				var data []byte
				var keys []string
				local, crlf := checkoutText(actual.Data)
				if crlf {
					before.Data, _ = checkoutText(before.Data)
					after.Data, _ = checkoutText(after.Data)
				}
				if disableNewPublication && k == "configs/config.yaml" {
					data, keys, err = mergeYAML(k, before.Data, local, after.Data, true)
				} else {
					data, keys, err = mergeContent(k, before.Data, local, after.Data)
				}
				if k == "README.md" && errors.Is(err, errOverlappingEdits) {
					c.Notes = append(c.Notes, readmeNote)
					continue
				}
				if err != nil {
					conflicts = append(conflicts, err)
					continue
				}
				if crlf {
					data = bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))
				}
				next.Data = data
				for _, key := range keys {
					c.ConfigKeys = append(c.ConfigKeys, k+" "+key)
				}
			}
			if actual.Present && before.Mode == after.Mode {
				next.Mode = actual.Mode
			}
		}
		if !actual.equal(next) {
			c.files[k] = replacement{k, actual, next}
		}
	}
	if err := errors.Join(conflicts...); err != nil {
		return c, err
	}
	c.inputs, err = snapshot(ctx, dir, nil, c.files)
	if err != nil {
		return c, err
	}
	c.Regenerated, c.PossiblyRemoved, err = c.regeneratedPaths(dir)
	return c, err
}

func needsBusinessBinding(originals, targets map[string]File, module string) bool {
	for k, file := range targets {
		if _, existed := originals[k]; !existed && businessBinding(k, file.Data, module) {
			return true
		}
	}
	return false
}

// independentBindings renders the changes that can still be wired when the project
// has replaced Hello. Shared DI files can contain both those changes and manual bindings.
func independentBindings(pack *Pack, installed Project, originals map[string]File, added []string) (map[string]File, error) {
	automatic := originals
	if len(added) == 1 {
		return automatic, nil
	}
	for _, name := range added {
		candidate := installed
		components, err := pack.Catalog.Resolve(installed.Components, []string{name})
		if err != nil {
			// A prerequisite in the full selection may itself require a manual binding.
			continue
		}
		candidate.Components = components
		files, err := pack.Render(candidate)
		if err != nil {
			return nil, err
		}
		if !needsBusinessBinding(originals, files, installed.Module) {
			installed, automatic = candidate, files
		}
	}
	return automatic, nil
}

func declaresType(data []byte, name string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", data, 0)
	if err != nil {
		return false
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok {
			for _, s := range g.Specs {
				if t, ok := s.(*ast.TypeSpec); ok && t.Name.Name == name {
					return true
				}
			}
		}
	}
	return false
}

func helloFile(name string) bool {
	base := path.Base(name)
	return strings.Contains(name, "/hello/") || base == "hello.go" || base == "hello_test.go"
}

// A replaced business domain owns its entry points. Component config and standalone
// clients still install; the project can bind those clients to its own ports.
func businessBinding(k string, data []byte, module string) bool {
	if helloFile(k) || strings.HasPrefix(k, "internal/interfaces/") {
		return true
	}
	if !strings.HasSuffix(k, ".go") {
		return false
	}
	for _, root := range []string{"/internal/domain/hello", "/internal/application/hello", "/internal/infrastructure/persistence/entity/hello", "/internal/infrastructure/persistence/repository/hello", "/internal/interfaces"} {
		if bytes.Contains(data, []byte(module+root+"/")) || bytes.Contains(data, []byte(module+root+"\"")) {
			return true
		}
	}
	return bytes.Contains(data, []byte("a.Hello"))
}
