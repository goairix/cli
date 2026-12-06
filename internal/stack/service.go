package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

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
	if overlaps(root, target) {
		return Service{}, false, fmt.Errorf("stack and service directories overlap: %s, %s", root, target)
	}
	if err := (scaffold.Project{Name: alias, Module: module}).Validate(); err != nil {
		return Service{}, false, err
	}
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return Service{}, false, err
	}
	entry := Service{Path: filepath.ToSlash(relative)}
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
		if err != nil {
			return entry, false, err
		}
		pr, err := scaffold.ReadProject(d)
		_ = d.Close()
		if err != nil {
			return entry, false, fmt.Errorf("service %s: %w", name, err)
		}
		if pr.Module == module {
			return entry, false, fmt.Errorf("services %s and %s share Go module %s", name, alias, module)
		}
	}
	return entry, same, nil
}

func validateRegistration(root, alias string, s Service, m Manifest) error {
	if m.Services == nil {
		m.Services = map[string]Service{}
	}
	m.Services[alias] = s
	_, err := BuildPlan(root, m)
	return err
}

// AddService reads the business repository and commits only the stack manifest.
func AddService(ctx context.Context, root, path, alias string, dry bool) error {
	return AttachService(ctx, root, path, alias, nil, dry)
}

// ServiceAttachment contains the deployment choices available for an existing checkout.
type ServiceAttachment struct {
	ServicePlan
	Manifest      Manifest
	Registered    bool
	HasGRPCClient bool
	GatewayNote   string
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
		a.GatewayNote = "dynamic registration requires the gateway component"
	case g.Mode == "external" && g.Discovery == "registry" && g.Pools[a.Name] == "":
		a.GatewayNote = fmt.Sprintf("no external gateway pool assigned to %s", a.Name)
	case g.Mode == "external" && g.Discovery == "static":
		a.GatewayNote = "an external static gateway needs a reachable http.publish address"
	default:
		a.Binding.HTTP = &HTTPBinding{Route: &Route{Prefix: "/api/" + a.Alias, StripPrefix: true}}
	}
}

// AttachService selects bindings before taking the write lock. Repeated additions keep the saved entry.
func AttachService(ctx context.Context, root, path, alias string, choose func(ServiceAttachment) (Service, error), dry bool) error {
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
	if err := rejectProjectAncestors(filepath.Dir(target)); err != nil {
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
		// Other services can be added while the operator answers; BuildPlan rechecks them under the lock.
		deployment := m
		deployment.Services = nil
		if !write || choose == nil {
			base, err := resolveService(root, alias, s, m)
			if err != nil {
				return err
			}
			attachment := ServiceAttachment{
				ServicePlan:   base,
				Manifest:      m,
				Registered:    same,
				HasGRPCClient: p.Has("grpc-client"),
			}
			if !same {
				attachment.setDefaults(p)
			}
			selected = attachment.Binding
			if choose != nil {
				selected, err = choose(attachment)
				if err != nil {
					return err
				}
			}
			preview = deployment
		} else if !same && !reflect.DeepEqual(deployment, preview) {
			return errors.New("stack manifest changed since the binding preview; retry service add")
		}
		selected.Path = s.Path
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
		if err := rejectProjectAncestors(filepath.Dir(target)); err != nil {
			return err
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
