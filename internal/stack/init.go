package stack

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/scaffold"
)

// Init publishes a complete stack directory under the parent checked at entry.
func Init(parent string, m Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	target := filepath.Join(parent, m.Name)
	if err := CheckNewDirectory(target); err != nil {
		return err
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	check := func() error {
		if err := checkOpenPath(dir, parent); err != nil {
			return err
		}
		return CheckNewDirectory(target)
	}
	if err := check(); err != nil {
		return err
	}
	temp := ".goairix-init-" + rand.Text()
	if err := dir.Mkdir(temp, 0700); err != nil {
		return err
	}
	stage, err := dir.OpenRoot(temp)
	if err != nil {
		return err
	}
	defer func() { _ = stage.Close() }()
	work := func() error {
		if err := replaceFile(stage, ".gitignore", nil, []byte(".goairix/\nlocal/\n/.go/\n"), 0644); err != nil {
			return err
		}
		if g := m.Gateway; g != nil && g.Mode == "managed" {
			// Resolve the checkout against the directory that will contain the published manifest.
			root, err := canonicalPath(target)
			if err != nil {
				return err
			}
			source := g.source().Path
			checkout, err := canonicalPath(servicePath(root, source))
			if err != nil {
				return err
			}
			relative, err := serviceRelativePath(root, checkout)
			if err != nil {
				return err
			}
			if filepath.IsLocal(relative) && !filepath.IsLocal(source) {
				gateway := *g
				gateway.Path = relative
				m.Gateway = &gateway
			}
			if err := ignoreNewService(stage, relative, true); err != nil {
				return err
			}
		}
		manifest, err := yaml.Marshal(m)
		if err != nil {
			return err
		}
		if err := replaceFile(stage, ManifestFile, nil, manifest, 0644); err != nil {
			return err
		}
		if err := scaffold.InstallSkill(stage); err != nil {
			return err
		}
		if err := stage.Chmod(".", 0755); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		return scaffold.PublishCandidate(dir, stage, temp, m.Name)
	}
	if err := work(); err != nil {
		return errors.Join(err, scaffold.RemoveCandidate(dir, stage, temp))
	}
	return nil
}
