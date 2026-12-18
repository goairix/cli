package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const serviceJournal = "service-new.json"
const operationMarker = "goairix-stack-operation"

type serviceOperation struct {
	ID, Target, Alias, Module, ManifestDigest, ParentID, CandidateID, Stage string
	Components                                                              []string
	Entry                                                                   Service
}

type serviceCreator struct {
	action     *locale.Message
	choose     BindingSelector
	generate   func(context.Context, *os.Root, scaffold.Project) error
	checkpoint func(string) error
}

func (c serviceCreator) point(stage string) error {
	if c.checkpoint != nil {
		return c.checkpoint(stage)
	}
	return nil
}

// NewService publishes a verified candidate and resumes only its recorded directory identity.
func NewService(ctx context.Context, root, name, module, dir string, components []string, dry bool) error {
	return ApplyNewService(ctx, root, name, module, dir, components, nil, nil, dry)
}

// ApplyNewService journals the requested bindings together with the generated project identity.
func ApplyNewService(ctx context.Context, root, name, module, dir string, components []string, choose BindingSelector, chooseGo LocalGoChoice, dry bool) error {
	return ApplyNewServiceWithProxy(ctx, root, name, module, dir, components, choose, chooseGo, nil, dry)
}

// ApplyNewServiceWithProxy journals the requested bindings and optionally asks for a network proxy
// before downloading a Go SDK or generating the candidate service.
func ApplyNewServiceWithProxy(ctx context.Context, root, name, module, dir string, components []string, choose BindingSelector, chooseGo LocalGoChoice, askProxy ProxyPrompt, dry bool) error {
	generate := func(ctx context.Context, dir *os.Root, project scaffold.Project) error {
		var sdk string
		var err error
		if chooseGo != nil {
			ctx, sdk, err = stackGoWithProxy(ctx, root, chooseGo, askProxy)
		} else {
			ctx, sdk, err = resolveBuildGoWithProxy(ctx, root, askProxy)
		}
		if err != nil {
			return err
		}
		ctx, err = resolveProxyContext(ctx, askProxy, scaffold.GoModuleProbeURL(ctx))
		if err != nil {
			return err
		}
		return scaffold.GenerateCandidate(ctx, dir, project, sdk)
	}
	return (serviceCreator{choose: choose, generate: generate}).run(ctx, root, name, module, dir, components, dry)
}

// PreviewNewService validates the same operation and describes any pending recovery.
func PreviewNewService(ctx context.Context, root, name, module, dir string, components []string, choose BindingSelector) (locale.Message, error) {
	var action locale.Message
	runner := serviceCreator{action: &action, choose: choose}
	err := runner.run(ctx, root, name, module, dir, components, true)
	return action, err
}

func (t *creation) describe(en, zh string) error {
	if t.action != nil {
		*t.action = locale.Message{
			En: fmt.Sprintf("%s %s (%s)\nGo module: %s", en, t.project.Name, t.target, t.project.Module),
			Zh: fmt.Sprintf("%s %s（%s）\nGo 模块：%s", zh, t.project.Name, t.target, t.project.Module),
		}
	}
	return nil
}

func stateDirectory(r *os.Root, create bool) (*os.Root, error) {
	info, err := r.Lstat(".goairix")
	if errors.Is(err, os.ErrNotExist) && create {
		if err = mkdirPrivateAt(r, ".goairix"); err != nil {
			return nil, err
		}
		if err = syncDirectory(r, "."); err != nil {
			return nil, err
		}
		info, err = r.Lstat(".goairix")
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New(".goairix must be a directory")
	}
	return r.OpenRoot(".goairix")
}

func openCandidate(parent *os.Root, name, id string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not the operation directory", name)
	}
	d, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := directoryID(d)
	if err != nil || id == "" || actual != id {
		_ = d.Close()
		return nil, fmt.Errorf("directory identity differs from operation log at %s; inspect it before retrying", name)
	}
	return d, nil
}

func markerDirectory(d *os.Root) (*os.Root, error) {
	info, err := d.Lstat(".git")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("operation requires original .git directory")
	}
	return d.OpenRoot(".git")
}

// A creation spans two filesystems. Keep each open root and the original manifest until both commits finish.
type creation struct {
	serviceCreator
	ctx                                   context.Context
	stack, parent, state                  *os.Root
	root, rootArg, dest, target, parentID string
	project                               scaffold.Project
	pack                                  *scaffold.Pack
	config                                []byte
	selected                              Service
	manifest                              Manifest
	original, journal                     []byte
	op                                    serviceOperation
	registered                            bool
}

func (c serviceCreator) run(ctx context.Context, rootArg, name, module, dir string, components []string, dry bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := checkStackDirectory(rootArg)
	if err != nil {
		return err
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	if !validName(name) {
		return locale.Errorf("invalid stack service alias %s", "stack 服务别名 %s 无效", name)
	}
	if dir == "" {
		dir = name
	}
	dest := servicePath(root, dir)
	target, err := canonicalPath(dest)
	if err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	parentID, err := directoryID(parent)
	if err != nil {
		return err
	}
	stack, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = stack.Close() }()
	req := creation{
		serviceCreator: c,
		ctx:            ctx,
		stack:          stack,
		parent:         parent,
		root:           root,
		rootArg:        rootArg,
		dest:           dest,
		target:         target,
		parentID:       parentID,
		pack:           pack,
	}
	if err := req.execute(true, name, module, components); err != nil || dry {
		return err
	}
	return scaffold.WithDirectoryLock(ctx, root, func(r *os.Root) error {
		if err := checkOpenPath(r, rootArg); err != nil {
			return err
		}
		return req.execute(false, name, module, components)
	})
}

func (t *creation) checkPaths() error {
	if err := t.ctx.Err(); err != nil {
		return err
	}
	if err := checkOpenPath(t.stack, t.rootArg); err != nil {
		return err
	}
	if _, err := checkStackDirectory(t.rootArg); err != nil {
		return err
	}
	if err := checkOpenPath(t.parent, filepath.Dir(t.dest)); err != nil {
		return err
	}
	real, err := canonicalPath(t.dest)
	if err != nil {
		return err
	}
	if real != t.target {
		return fmt.Errorf("target path changed: %s", t.dest)
	}
	return rejectProjectAncestors(filepath.Dir(real), t.root)
}

// execute reloads the manifest and journal under the write lock, retaining the operator's selection.
func (t *creation) execute(preview bool, name, module string, components []string) error {
	if err := t.checkPaths(); err != nil {
		return err
	}
	previous := t.manifest.workspaceSettings()
	var err error
	t.manifest, t.original, err = readManifestSnapshot(t.stack, t.root)
	if err != nil {
		return err
	}
	if preview {
		if module == "" {
			if t.manifest.GoModulePrefix == "" {
				return locale.Errorf("set --go-module or configure goModulePrefix in the stack manifest", "请传入 --go-module 或在 stack 清单中配置 goModulePrefix")
			}
			module = t.manifest.serviceModule(name)
		}
		t.project, err = scaffold.NewProject(t.pack, name, module, components)
		if err != nil {
			return err
		}
	}
	var entry Service
	entry, t.registered, err = checkRegistration(t.root, t.target, t.project.Name, t.project.Module, t.manifest)
	if err != nil {
		return err
	}
	if err := ignoreNewService(t.stack, entry.Path, false); err != nil {
		return err
	}
	previousJournal := t.journal
	t.journal = nil
	t.state, err = stateDirectory(t.stack, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if t.state != nil {
		defer func() { _ = t.state.Close() }()
		t.journal, err = regularFile(t.state, serviceJournal)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !preview && (!bytes.Equal(previousJournal, t.journal) || !reflect.DeepEqual(previous, t.manifest.workspaceSettings())) {
		return errors.New("stack deployment or pending creation changed since preview; retry service new")
	}
	hash := sha256.Sum256(t.original)
	digest := hex.EncodeToString(hash[:])
	if t.journal == nil {
		if err := requireAbsent(t.dest); err != nil {
			return err
		}
		if t.registered {
			return locale.Errorf("service %s already registered", "服务 %s 已登记", t.project.Name)
		}
		if preview {
			if err := t.selectBindings(entry); err != nil {
				return err
			}
		}
		withService := t.manifest.withService(t.project.Name, t.selected)
		if _, err := buildWorkspacePlan(t.root, withService, t.resolveService); err != nil {
			return err
		}
		if preview {
			return t.describe("Create and register", "创建并登记服务")
		}
		if t.state == nil {
			t.state, err = stateDirectory(t.stack, true)
			if err != nil {
				return err
			}
			defer func() { _ = t.state.Close() }()
		}
		t.op = serviceOperation{
			ID:             rand.Text(),
			Target:         t.target,
			Alias:          t.project.Name,
			Module:         t.project.Module,
			Components:     t.project.Components,
			ManifestDigest: digest,
			ParentID:       t.parentID,
			Entry:          t.selected,
			Stage:          "building",
		}
		if err := t.save(); err != nil {
			return err
		}
	} else if err := t.resume(entry, digest); err != nil {
		return err
	}

	_, err = t.parent.Lstat(filepath.Base(t.target))
	if errors.Is(err, os.ErrNotExist) {
		if t.registered || t.op.Stage == "registered" {
			return fmt.Errorf("registered target disappeared: %s", t.target)
		}
		if err := requireAbsent(t.dest); err != nil {
			return err
		}
		if err := t.prepareAndPublish(preview); err != nil || preview {
			return err
		}
	} else if err != nil {
		return err
	}
	return t.finish(preview)
}

// selectBindings uses the generated baseline before creating a directory or taking the write lock.
func (t *creation) selectBindings(entry Service) error {
	files, err := t.pack.Render(t.project)
	if err != nil {
		return err
	}
	t.config = files["configs/config.yaml"].Data
	base, err := t.resolveService(t.root, t.project.Name, entry, t.manifest)
	if err != nil {
		return err
	}
	t.selected, err = t.choose.selectFor(t.manifest, t.project, base, false)
	if err != nil {
		return err
	}
	return nil
}

// The candidate exists only in the selected template until generation; existing services use their checkouts.
func (t *creation) resolveService(root, alias string, binding Service, m Manifest) (ServicePlan, error) {
	if alias != t.project.Name {
		return previewService(root, alias, binding, m)
	}
	s := ServicePlan{
		Alias:      alias,
		Path:       t.target,
		Module:     t.project.Module,
		Components: t.project.Components,
		Binding:    binding,
	}
	err := prepareBindings(root, t.project, t.config, &s, m)
	return s, err
}

func (t *creation) resume(entry Service, digest string) error {
	if err := json.Unmarshal(t.journal, &t.op); err != nil {
		return fmt.Errorf("invalid service creation journal: %w", err)
	}
	o := t.op
	if !filepath.IsLocal(o.ID) || filepath.Base(o.ID) != o.ID || len(o.ID) < 16 || o.Target != t.target || o.Alias != t.project.Name || o.Module != t.project.Module || !slices.Equal(o.Components, t.project.Components) || o.ParentID != t.parentID {
		return errors.New("pending service creation belongs to another request or directory; inspect .goairix/service-new.json")
	}
	if o.Stage != "building" && o.Stage != "prepared" && o.Stage != "registered" {
		return errors.New("invalid service creation stage")
	}
	// Before registration the journal is the source of the confirmed bindings, including explicit opt-outs.
	if o.Entry.Path != entry.Path || (!t.registered && o.ManifestDigest != digest) || (t.registered && !reflect.DeepEqual(entry, o.Entry)) {
		return fmt.Errorf("%s changed after service creation began", ManifestFile)
	}
	return nil
}

func (t *creation) save() error {
	next, err := json.Marshal(t.op)
	if err != nil {
		return err
	}
	if err := replaceFile(t.state, serviceJournal, t.journal, next, 0600); err != nil {
		return err
	}
	t.journal = next
	return nil
}

func (t *creation) checkJournal() error {
	now, err := regularFile(t.state, serviceJournal)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, t.journal) {
		return errors.New("operation journal changed")
	}
	return nil
}

func (t *creation) clear() error {
	if err := t.checkJournal(); err != nil {
		return err
	}
	if err := t.state.Remove(serviceJournal); err != nil {
		return err
	}
	return syncDirectory(t.state, ".")
}

func (t *creation) checkProject(d *os.Root) error {
	p, err := scaffold.ReadProject(d)
	if err != nil {
		return err
	}
	if p.Module != t.project.Module || p.Name != t.project.Name {
		return errors.New("project identity differs from operation journal")
	}
	return nil
}

func (t *creation) checkMarker(git *os.Root) (bool, error) {
	marker, err := regularFile(git, operationMarker)
	if errors.Is(err, os.ErrNotExist) && t.op.Stage == "registered" && t.registered {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if string(marker) != t.op.ID {
		return false, fmt.Errorf("operation marker mismatch for %s", t.target)
	}
	return true, nil
}

func (t *creation) prepareAndPublish(preview bool) error {
	name := ".goairix-new-" + t.op.ID
	stage, err := openCandidate(t.parent, name, t.op.CandidateID)
	if err != nil && (!errors.Is(err, os.ErrNotExist) || t.op.Stage != "building") {
		return err
	}
	if stage != nil {
		defer func(held *os.Root) { _ = held.Close() }(stage)
		if t.op.Stage == "building" {
			if preview {
				return t.describe("Regenerate the interrupted candidate for", "重新生成中断的候选服务")
			}
			if err := t.checkJournal(); err != nil {
				return err
			}
			if err := scaffold.RemoveCandidate(t.parent, stage, name); err != nil {
				return err
			}
			stage = nil
		}
	}
	if stage == nil {
		if preview {
			return t.describe("Resume generation for", "继续生成服务")
		}
		if err := t.checkPaths(); err != nil {
			return err
		}
		if err := t.parent.Mkdir(name, 0700); err != nil {
			return err
		}
		stage, err = t.parent.OpenRoot(name)
		if err != nil {
			return err
		}
		defer func() { _ = stage.Close() }()
		if err := t.generateAndMark(stage, name); err != nil {
			return err
		}
	}
	if err := t.checkPaths(); err != nil {
		return err
	}
	if err := t.checkJournal(); err != nil {
		return err
	}
	now, err := regularFile(t.stack, ManifestFile)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, t.original) {
		return errors.New("manifest changed before service publication")
	}
	if err := t.checkProject(stage); err != nil {
		return err
	}
	git, err := markerDirectory(stage)
	if err != nil {
		return err
	}
	_, err = t.checkMarker(git)
	if err := errors.Join(err, git.Close()); err != nil {
		return err
	}
	// Validate the generated configuration and actual registration names before publication.
	candidateEntry := t.op.Entry
	candidateEntry.Path = filepath.Join(filepath.Dir(t.target), name)
	if err := validateRegistration(t.root, t.project.Name, candidateEntry, t.manifest); err != nil {
		return err
	}
	if preview {
		return t.describe("Publish and register the prepared candidate for", "发布并登记已准备好的候选服务")
	}
	if err := t.checkPaths(); err != nil {
		return err
	}
	if err := scaffold.PublishCandidate(t.parent, stage, name, filepath.Base(t.target)); err != nil {
		return err
	}
	return t.point("published")
}

func (t *creation) generateAndMark(stage *os.Root, name string) error {
	var err error
	t.op.CandidateID, err = directoryID(stage)
	if err != nil {
		return err
	}
	if err := syncDirectory(t.parent, "."); err != nil {
		return err
	}
	if err := t.save(); err != nil {
		return err
	}
	genCtx := scaffold.ContextWithGoProxy(t.ctx, t.manifest.GoProxy)
	if err := t.generate(genCtx, stage, t.project); err != nil {
		if e := t.checkPaths(); e != nil {
			return errors.Join(err, e)
		}
		if e := t.checkJournal(); e != nil {
			return errors.Join(err, e)
		}
		if e := scaffold.RemoveCandidate(t.parent, stage, name); e != nil {
			return errors.Join(err, e)
		}
		return errors.Join(err, t.clear())
	}
	if err := t.checkPaths(); err != nil {
		return err
	}
	git, err := markerDirectory(stage)
	if err != nil {
		return err
	}
	defer func() { _ = git.Close() }()
	if err := replaceFile(git, operationMarker, nil, []byte(t.op.ID), 0600); err != nil {
		return err
	}
	t.op.Stage = "prepared"
	if err := t.save(); err != nil {
		return err
	}
	return t.point("prepared")
}

func (t *creation) finish(preview bool) error {
	if t.op.Stage == "building" {
		return fmt.Errorf("target already exists without completed publication: %s", t.target)
	}
	if err := t.checkPaths(); err != nil {
		return err
	}
	published, err := openCandidate(t.parent, filepath.Base(t.target), t.op.CandidateID)
	if err != nil {
		return err
	}
	defer func() { _ = published.Close() }()
	git, err := markerDirectory(published)
	if err != nil {
		return err
	}
	defer func() { _ = git.Close() }()
	marker, err := t.checkMarker(git)
	if err != nil {
		return err
	}
	if !t.registered {
		if t.op.Stage == "registered" {
			return errors.New("registered manifest entry disappeared")
		}
		if err := t.checkProject(published); err != nil {
			return err
		}
		if err := validateRegistration(t.root, t.project.Name, t.op.Entry, t.manifest); err != nil {
			return err
		}
	}
	if preview {
		if t.registered {
			return t.describe("Clean up the completed registration for", "清理已完成登记的服务现场")
		}
		return t.describe("Register the published project for", "登记已发布的服务项目")
	}
	if err := t.checkPaths(); err != nil {
		return err
	}
	if err := checkOpenPath(published, t.dest); err != nil {
		return err
	}
	if err := t.checkJournal(); err != nil {
		return err
	}
	if err := ignoreNewService(t.stack, t.op.Entry.Path, true); err != nil {
		return err
	}
	if !t.registered {
		if err := registerService(t.stack, t.original, t.op.Alias, t.op.Entry); err != nil {
			return err
		}
		if err := t.point("registered"); err != nil {
			return err
		}
	}
	if t.op.Stage != "registered" {
		t.op.Stage = "registered"
		if err := t.save(); err != nil {
			return err
		}
	}
	if marker {
		if err := git.Remove(operationMarker); err != nil {
			return err
		}
		if err := syncDirectory(git, "."); err != nil {
			return err
		}
	}
	if err := t.point("unmarked"); err != nil {
		return err
	}
	if err := t.clear(); err != nil {
		return err
	}
	_, _, _ = SyncWorkspaceGoWork(t.root)
	_ = SyncWorkspaceAgentDocs(t.root)
	RefreshExistingIDEConfigs(t.root)
	return nil
}
