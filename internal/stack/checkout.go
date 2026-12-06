package stack

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

var scpRepository = regexp.MustCompile(`^([[:alnum:]_][[:alnum:]_.-]*@)?[[:alnum:]][[:alnum:].-]*:[^:/[:space:]][^[:space:]]*$`)

// ValidateSource checks the optional repository and development branch as one binding.
func (s Service) ValidateSource() error {
	if s.Repo == "" && s.Branch == "" {
		return nil
	}
	if s.Repo == "" || !validCloneBranch(s.Branch) {
		return locale.Errorf("provide repo and a Git branch name together", "请同时指定 repo 和有效的 Git 分支名")
	}
	if !strings.ContainsAny(s.Repo, "\r\n\x00") {
		if scpRepository.MatchString(s.Repo) || filepath.IsAbs(s.Repo) {
			return nil
		}
		u, err := url.Parse(s.Repo)
		if err == nil && u.RawQuery == "" && u.Fragment == "" && u.Path != "" {
			switch u.Scheme {
			case "http", "https":
				if u.Hostname() != "" && u.User == nil {
					return nil
				}
			case "ssh":
				if u.Hostname() != "" {
					if _, password := u.User.Password(); !password {
						return nil
					}
				}
			case "file":
				if u.Host == "" && u.User == nil && filepath.IsAbs(u.Path) {
					return nil
				}
			}
		}
	}
	return locale.Errorf("invalid repo; use an HTTP(S), SSH or local Git repository without embedded credentials", "repo 地址无效，请使用 HTTP(S)、SSH 或本地 Git 仓库，并通过 Git 配置提供凭据")
}

func validCloneBranch(branch string) bool {
	if branch == "" || branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") ||
		strings.ContainsAny(branch, " ~^:?*[\\") || strings.Contains(branch, "..") ||
		strings.Contains(branch, "@{") || strings.IndexFunc(branch, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// PreviewPlan leaves absent checkouts unresolved; deployment validates their actual contents after cloning.
func PreviewPlan(root string, m Manifest) (Plan, error) {
	return buildPlan(root, m, previewService)
}

func previewService(root, alias string, binding Service, m Manifest) (ServicePlan, error) {
	path := servicePath(root, binding.Path)
	if _, err := os.Lstat(path); binding.Repo != "" && errors.Is(err, os.ErrNotExist) {
		target, err := cloneDestination(root, binding.Path)
		return ServicePlan{Alias: alias, Path: target, Binding: binding, PendingClone: true}, err
	}
	// An env file shared with an absent checkout can only be validated after cloning.
	if env := binding.EnvFile; env != "" {
		for _, other := range m.Services {
			checkout := servicePath(root, other.Path)
			if other.Repo == "" || !containsPath(checkout, servicePath(root, env)) {
				continue
			}
			if _, err := os.Lstat(checkout); errors.Is(err, os.ErrNotExist) {
				binding.EnvFile = ""
				service, err := resolveService(root, alias, binding, m)
				service.Binding.EnvFile = env
				return service, err
			}
		}
	}
	return resolveService(root, alias, binding, m)
}

// Only absent directories inside this stack can be populated from a shared manifest.
func cloneDestination(root, name string) (string, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return "", err
	}
	target, err := canonicalPath(servicePath(root, name))
	if err != nil {
		return "", err
	}
	rel, err := serviceRelativePath(root, target)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(name) || !filepath.IsLocal(rel) {
		return "", locale.Errorf("missing external checkout %s: clone it manually or use a path inside the stack", "外部服务目录 %s 不存在，请手动克隆或改用 stack 内的路径", name)
	}
	return target, nil
}

func prepareServiceSources(ctx context.Context, root string, m Manifest) (Plan, error) {
	root, err := canonicalPath(root)
	if err != nil {
		return Plan{}, err
	}
	for _, binding := range m.Services {
		if binding.Repo == "" {
			continue
		}
		if _, err := os.Lstat(servicePath(root, binding.Path)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		preview, err := PreviewPlan(root, m)
		if err != nil {
			return Plan{}, err
		}
		for _, service := range preview.Services {
			if service.PendingClone {
				if err := cloneService(ctx, root, service); err != nil {
					return Plan{}, locale.Errorf("clone service %s (branch %s): %w", "克隆服务 %s（分支 %s）：%w", service.Alias, service.Binding.Branch, err)
				}
			}
		}
		break
	}
	return BuildPlan(root, m)
}

// Publish a complete checkout without replacing a directory created while Git was running.
func cloneService(ctx context.Context, root string, service ServicePlan) (err error) {
	stack, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = stack.Close() }()
	path := filepath.Clean(service.Binding.Path)
	if err := stack.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	parent, err := stack.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	temp := ".goairix-clone-" + rand.Text()
	if err := parent.Mkdir(temp, 0700); err != nil {
		return err
	}
	candidate, err := parent.OpenRoot(temp)
	if err != nil {
		return err
	}
	defer func() { _ = candidate.Close() }()
	defer func() {
		if err != nil {
			if _, statErr := parent.Lstat(temp); !errors.Is(statErr, os.ErrNotExist) {
				err = errors.Join(err, scaffold.RemoveCandidate(parent, candidate, temp))
			}
		}
	}()
	if err := scaffold.CloneBranch(ctx, candidate, service.Binding.Repo, service.Binding.Branch); err != nil {
		return err
	}
	if _, err := scaffold.ReadProject(candidate); err != nil {
		return err
	}
	target, err := cloneDestination(root, path)
	if err != nil {
		return err
	}
	if target != service.Path {
		return fmt.Errorf("checkout path changed: %s", path)
	}
	if err := checkOpenPath(parent, filepath.Dir(target)); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return err
	}
	if err := ignoreNewService(stack, rel, true); err != nil {
		return err
	}
	return scaffold.PublishCandidate(parent, candidate, temp, filepath.Base(target))
}
