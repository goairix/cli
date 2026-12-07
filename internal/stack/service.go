package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func servicePath(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

func checkOpenPath(r *os.Root, path string) error {
	a, err := r.Stat(".")
	if err != nil {
		return err
	}
	b, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(a, b) {
		return fmt.Errorf("directory identity changed: %s", path)
	}
	return nil
}

func readManifestSnapshot(r *os.Root, root string) (Manifest, []byte, error) {
	b, err := regularFile(r, ManifestFile)
	if err != nil {
		return Manifest{}, nil, err
	}
	m, err := Load(root)
	if err != nil {
		return Manifest{}, nil, err
	}
	now, err := regularFile(r, ManifestFile)
	if err != nil {
		return Manifest{}, nil, err
	}
	if !bytes.Equal(now, b) {
		return Manifest{}, nil, errors.New("stack manifest changed while reading")
	}
	return m, b, checkOpenPath(r, root)
}

func checkRegistration(root, target, alias, module string, m Manifest) (Service, bool, error) {
	if err := (scaffold.Project{Name: alias, Module: module}).Validate(); err != nil {
		return Service{}, false, err
	}
	relative, err := serviceRelativePath(root, target)
	if err != nil {
		return Service{}, false, err
	}
	entry := Service{Path: relative}
	if g := m.Gateway; g != nil && g.Mode == "managed" {
		path, err := canonicalPath(servicePath(root, g.source().Path))
		if err != nil {
			return entry, false, err
		}
		if alias == "gateway" || overlaps(path, target) {
			return entry, false, fmt.Errorf("service %s conflicts with managed gateway %s", alias, path)
		}
	}
	same := false
	var aliases []string
	for name := range m.Services {
		aliases = append(aliases, name)
	}
	sort.Strings(aliases)
	for _, name := range aliases {
		s := m.Services[name]
		other, err := canonicalPath(servicePath(root, s.Path))
		if err != nil {
			return entry, false, err
		}
		if name == alias && other == target {
			entry = s
			same = true
			continue
		}
		if name == alias || overlaps(other, target) {
			return entry, false, fmt.Errorf("service %s (%s) conflicts with %s (%s)", name, other, alias, target)
		}
		d, err := os.OpenRoot(other)
		if errors.Is(err, os.ErrNotExist) && s.Repo != "" {
			if _, err := cloneDestination(root, s.Path); err != nil {
				return entry, false, err
			}
			continue // Its module identity is checked once the missing source is available.
		}
		if err != nil {
			return entry, false, err
		}
		pr, err := scaffold.ReadProject(d)
		_ = d.Close()
		if err != nil {
			return entry, false, locale.Errorf("service %s: %w", "服务 %s：%w", name, err)
		}
		if pr.Module == module {
			return entry, false, fmt.Errorf("services %s and %s share Go module %s", name, alias, module)
		}
	}
	return entry, same, nil
}

// withService builds the candidate manifest without mutating the snapshot used for publication.
func (m Manifest) withService(alias string, s Service) Manifest {
	m.Services = maps.Clone(m.Services)
	if m.Services == nil {
		m.Services = map[string]Service{}
	}
	m.Services[alias] = s
	return m
}

func validateRegistration(root, alias string, s Service, m Manifest) error {
	_, err := PreviewPlan(root, m.withService(alias, s))
	return err
}

// AddService reads the business repository and records its deployment bindings in the stack.
func AddService(ctx context.Context, root, path, alias string, dry bool) error {
	return AttachService(ctx, root, path, alias, nil, dry)
}

// ServiceAttachment contains the deployment choices available for a service.
type ServiceAttachment struct {
	ServicePlan
	Manifest      Manifest
	Registered    bool
	HasGRPCClient bool
	GatewayNote   locale.Message
}

// BindingSelector optionally lets the caller customize a service's proposed deployment bindings.
type BindingSelector func(ServiceAttachment) (Service, error)

func (choose BindingSelector) selectFor(m Manifest, project scaffold.Project, base ServicePlan, registered bool) (Service, error) {
	a := ServiceAttachment{
		ServicePlan:   base,
		Manifest:      m,
		Registered:    registered,
		HasGRPCClient: project.Has("grpc-client"),
	}
	if !registered {
		a.setDefaults(project)
	}
	if choose == nil {
		return a.Binding, nil
	}
	selected, err := choose(a)
	selected.Path = base.Binding.Path
	return selected, err
}

// Service entries are checked separately so unrelated registrations can finish during a prompt.
func (m Manifest) deploymentSettings() Manifest {
	m.Services = nil
	return m
}

func (a *ServiceAttachment) setDefaults(project scaffold.Project) {
	m := a.Manifest
	if project.Has("config-center") && m.ConfigCenter != nil {
		a.Binding.ConfigKey = strings.TrimRight(m.ConfigCenter.KeyPrefix, "/") + "/" + a.Alias
	}
	if a.GRPCEnabled && project.Has("registry") && m.Registry != nil && m.Registry.GRPC != nil {
		a.Binding.GRPC = &GRPCBinding{Register: true}
	}
	g := m.Gateway
	if g == nil || !a.HTTPEnabled {
		return
	}
	switch {
	case g.Discovery == "registry" && !project.Has("gateway"):
		a.GatewayNote = locale.Message{
			En: "dynamic registration requires the gateway component",
			Zh: "动态注册需要 gateway 组件",
		}
	case g.Mode == "external" && g.Discovery == "registry" && g.Pools[a.Name] == "":
		a.GatewayNote = locale.Message{
			En: fmt.Sprintf("no external gateway pool assigned to %s", a.Name),
			Zh: fmt.Sprintf("外部网关尚未给 %s 分配服务池", a.Name),
		}
	case g.Mode == "external" && g.Discovery == "static":
		a.GatewayNote = locale.Message{
			En: "an external static gateway needs a reachable http.publish address",
			Zh: "外部静态网关需要一个可访问的 http.publish 地址",
		}
	default:
		a.Binding.HTTP = &HTTPBinding{Route: &Route{Prefix: "/api/" + a.Alias, StripPrefix: true}}
	}
}

// AttachService selects bindings before taking the write lock. Repeated additions keep the saved entry.
func AttachService(ctx context.Context, root, path, alias string, choose BindingSelector, dry bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rootArg := root
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	sourceArg := servicePath(root, path)
	target, err := canonicalPath(sourceArg)
	if err != nil {
		return err
	}
	if err := checkAttachmentAncestors(target, root); err != nil {
		return err
	}
	source, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	p, err := scaffold.ReadProject(source)
	if err != nil {
		return err
	}
	if alias == "" {
		alias = p.Name
	}
	sr, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = sr.Close() }()
	var selected Service
	var preview Manifest
	apply := func(r *os.Root, write bool) error {
		if err := checkOpenPath(sr, rootArg); err != nil {
			return err
		}
		if _, err := checkStackDirectory(rootArg); err != nil {
			return err
		}
		if err := checkOpenPath(source, sourceArg); err != nil {
			return err
		}
		m, b, err := readManifestSnapshot(r, root)
		if err != nil {
			return err
		}
		s, same, err := checkRegistration(root, target, alias, p.Module, m)
		if err != nil {
			return err
		}
		deployment := m.deploymentSettings()
		if !write || choose == nil {
			base, err := resolveService(root, alias, s, m)
			if err != nil {
				return err
			}
			selected, err = choose.selectFor(m, p, base, same)
			if err != nil {
				return err
			}
			preview = deployment
		} else if !same && !reflect.DeepEqual(deployment, preview) {
			return locale.Errorf("stack manifest changed since the binding preview; retry service add", "绑定预览后 stack 清单发生变化，请重新执行 service add")
		}
		if same && !reflect.DeepEqual(s, selected) {
			return fmt.Errorf("%s already registered; edit %s to change its bindings", alias, ManifestFile)
		}
		s = selected
		if err := validateRegistration(root, alias, s, m); err != nil {
			return err
		}
		if err := checkOpenPath(source, sourceArg); err != nil {
			return err
		}
		if err := checkAttachmentAncestors(target, root); err != nil {
			return err
		}
		if s.Repo != "" {
			if err := ignoreNewService(r, s.Path, write); err != nil {
				return err
			}
		}
		if !write || same {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return registerService(r, b, alias, s)
	}
	if err := apply(sr, false); err != nil || dry {
		return err
	}
	return scaffold.WithDirectoryLock(ctx, root, func(r *os.Root) error { return apply(r, true) })
}
