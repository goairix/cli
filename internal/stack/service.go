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

// AttachService records optional deployment bindings in the same manifest write as the new alias.
func AttachService(ctx context.Context, root, path, alias string, requested *Service, dry bool) error {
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
		if requested != nil {
			next := *requested
			next.Path = s.Path
			if same && !reflect.DeepEqual(s, next) {
				return fmt.Errorf("%s already registered; edit %s to change its bindings", alias, ManifestFile)
			}
			s = next
		}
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
