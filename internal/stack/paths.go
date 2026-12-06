package stack

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/goairix/cli/internal/locale"
)

// canonicalPath resolves the existing ancestor before appending missing components.
func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return resolveAncestor(abs)
}

func resolveAncestor(path string) (string, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return filepath.EvalSymlinks(path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err := resolveAncestor(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

func rejectProjectAncestors(dir string) error {
	for {
		for _, name := range []string{".git", "go.mod", ".goairix.yaml", "goairix.stack.yaml"} {
			path := filepath.Join(dir, name)
			if _, err := os.Lstat(path); err == nil {
				return locale.Errorf("directory belongs to existing project at %s", "目录属于已有项目：%s", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// CheckNewDirectory rejects occupied targets and writes inside other projects.
func CheckNewDirectory(path string) error {
	real, err := canonicalPath(path)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return locale.Errorf("target already exists: %s", "目标已存在：%s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return rejectProjectAncestors(filepath.Dir(real))
}

func checkStackDirectory(path string) (string, error) {
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	for _, marker := range []string{"go.mod", ".goairix.yaml"} {
		if _, err := os.Lstat(filepath.Join(root, marker)); err == nil {
			return "", locale.Errorf("stack root %s contains %s", "stack 根目录 %s 包含 %s，请使用独立的部署目录", root, marker)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return root, rejectProjectAncestors(filepath.Dir(root))
}

func overlaps(a, b string) bool {
	for _, p := range [][2]string{{a, b}, {b, a}} {
		rel, err := filepath.Rel(p[0], p[1])
		if err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}
