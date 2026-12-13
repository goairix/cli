package stack

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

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

// A service can live in its owning stack even when the stack has its own Git repository.
func rejectProjectAncestors(dir, stopAt string) error {
	marker, err := projectAncestor(dir, stopAt)
	if err != nil || marker == "" {
		return err
	}
	return projectAncestorError(marker)
}

func projectAncestorError(marker string) error {
	return locale.Errorf("directory belongs to existing project at %s", "目录属于已有项目：%s", marker)
}

func projectAncestor(dir, stopAt string) (string, error) {
	for dir != stopAt {
		for _, name := range []string{"go.mod", ".goairix.yaml", ManifestFile, ".git"} {
			path := filepath.Join(dir, name)
			if _, err := os.Lstat(path); err == nil {
				return path, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
	return "", nil
}

// Read-only attachment may cross a stack boundary, but never enter its reserved directories or a nested business project.
func checkAttachmentAncestors(target, root string) error {
	marker, err := projectAncestor(filepath.Dir(target), root)
	if err != nil || marker == "" {
		return err
	}
	if filepath.Base(marker) != ManifestFile {
		return projectAncestorError(marker)
	}
	info, err := os.Lstat(marker)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return projectAncestorError(marker)
	}
	owner, err := checkStackDirectory(filepath.Dir(marker))
	if err != nil {
		return err
	}
	_, err = serviceRelativePath(owner, target)
	return err
}

// CheckNewDirectory rejects occupied targets and writes inside other projects.
func CheckNewDirectory(path string) error {
	real, err := canonicalPath(path)
	if err != nil {
		return err
	}
	if err := requireAbsent(path); err != nil {
		return err
	}
	return rejectProjectAncestors(filepath.Dir(real), "")
}

func requireAbsent(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return locale.Errorf("target already exists: %s", "目标已存在：%s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// serviceRelativePath keeps stack metadata out of service build contexts.
// Both paths must be canonical so that a symlink cannot hide an overlap.
func serviceRelativePath(root, target string) (string, error) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if containsPath(target, root) {
		return "", locale.Errorf("service path overlaps stack: %s", "服务路径与 stack 根目录重叠：%s", target)
	}
	if filepath.IsLocal(rel) {
		first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		switch strings.ToLower(first) {
		case ".agents", ".git", ".gitignore", ".go", ".goairix", ".goairix.yaml", "go.mod", "go.work", "go.work.sum", ManifestFile, "goairix.stack.lock", "local", "AGENTS.md", "GEMINI.md", "CLAUDE.md":
			return "", locale.Errorf("reserved stack path: %s", "stack 保留路径：%s", target)
		}
		if err := rejectProjectAncestors(filepath.Dir(target), root); err != nil {
			return "", err
		}
	}
	return filepath.ToSlash(rel), nil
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
	return root, rejectProjectAncestors(filepath.Dir(root), "")
}

func containsPath(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && filepath.IsLocal(rel)
}

func overlaps(a, b string) bool {
	return containsPath(a, b) || containsPath(b, a)
}
