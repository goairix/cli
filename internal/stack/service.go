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
	return scaffold.CheckDirectoryPath(r, path)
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
	if m.GatewayEnabled() {
		path, err := canonicalPath(servicePath(root, m.Gateway.source().Path))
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
			continue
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

// AddService reads the business repository and registers its local workspace binding.
func AddService(ctx context.Context, root, path, alias string, dry bool) error {
	return AttachService(ctx, root, path, alias, nil, dry)
}

// ServiceAttachment describes a service's proposed local workspace bindings.
type ServiceAttachment struct {
	ServicePlan
	Manifest      Manifest
	Registered    bool
	HasGRPCClient bool
	GatewayNote   locale.Message
}

// BindingSelector optionally lets callers customize proposed workspace bindings.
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

func (m Manifest) workspaceSettings() Manifest {
	m.Services = nil
	return m
}

func (a *ServiceAttachment) setDefaults(project scaffold.Project) {
	m := a.Manifest
	if project.Has("config-center") && m.EtcdEnabled() {
		a.Binding.ConfigMode = "etcd"
	}
	if !m.GatewayEnabled() || !a.HTTPEnabled || m.Gateway.PreserveRoutes {
		return
	}
	if m.Gateway.EffectiveDiscovery() == "registry" && !project.Has("gateway") {
		a.GatewayNote = locale.Message{
			En: "registry discovery requires the gateway component — include `gateway` in --components or run `goairix add gateway` in the service directory",
			Zh: "registry 服务发现模式需要 gateway 组件 — 创建时加入 gateway 组件或在服务目录运行 `goairix add gateway`",
		}
		return
	}
	a.Binding.Route = &Route{Prefix: "/api/" + a.Alias, StripPrefix: true}
}

// AttachService registers an existing Goairix service directory in goairix.stack.yaml.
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
		ws := m.workspaceSettings()
		if !write || choose == nil {
			base, err := resolveService(root, alias, s, m)
			if err != nil {
				return err
			}
			selected, err = choose.selectFor(m, p, base, same)
			if err != nil {
				return err
			}
			preview = ws
		} else if !same && !reflect.DeepEqual(ws, preview) {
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
		if err := registerService(r, b, alias, s); err != nil {
			return err
		}
		_, _, _ = SyncWorkspaceGoWork(root)
		_ = SyncWorkspaceAgentDocs(root)
		RefreshExistingIDEConfigs(root)
		return nil
	}
	if err := apply(sr, false); err != nil || dry {
		return err
	}
	return scaffold.WithDirectoryLock(ctx, root, func(r *os.Root) error { return apply(r, true) })
}

// RemoveService removes a service entry from goairix.stack.yaml without deleting its source directory.
func RemoveService(ctx context.Context, root, alias string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	real, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	return scaffold.WithDirectoryLock(ctx, real, func(r *os.Root) error {
		m, b, err := readManifestSnapshot(r, real)
		if err != nil {
			return err
		}
		if _, ok := m.Services[alias]; !ok {
			return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
		}
		for _, other := range keys(m.Services) {
			if other == alias {
				continue
			}
			for _, key := range keys(m.Services[other].GRPCClients) {
				if m.Services[other].GRPCClients[key].Target == alias {
					return locale.Errorf(
						"cannot remove %q: services.%s.grpcClients.%s references it",
						"无法移除 %q：services.%s.grpcClients.%s 仍引用该服务",
						alias, other, key,
					)
				}
			}
		}
		if err := removeServiceFromManifest(r, b, alias); err != nil {
			return err
		}
		_, _, _ = SyncWorkspaceGoWork(real)
		_ = SyncWorkspaceAgentDocs(real)
		RefreshExistingIDEConfigs(real)
		return nil
	})
}
