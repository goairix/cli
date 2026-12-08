package stack

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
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
		if g := m.Gateway; g != nil && g.Mode == "managed" {
			m = m.withService("gateway", g.source())
		}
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
	preview, err := PreviewPlan(root, m)
	if err != nil {
		return Plan{}, err
	}
	var missing []ServicePlan
	if preview.gateway != nil && preview.gateway.PendingClone {
		missing = append(missing, *preview.gateway)
	}
	for _, s := range preview.Services {
		if s.PendingClone {
			missing = append(missing, s)
		}
	}
	if len(missing) == 0 {
		return preview, nil
	}
	if err := checkoutMissing(ctx, root, m, missing); err != nil {
		return Plan{}, err
	}
	return BuildPlan(root, m)
}

// Keep each Git checkout private until the whole deployment plan (including
// cross-service identities and shared env files) validates against its contents.
func checkoutMissing(ctx context.Context, root string, m Manifest, services []ServicePlan) (err error) {
	stack, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = stack.Close() }()
	type checkout struct {
		service           ServicePlan
		parent, candidate *os.Root
		temp              string
	}
	var pending []checkout
	staged := map[string]string{}
	for _, s := range services {
		parentPath := filepath.Dir(filepath.Clean(s.Binding.Path))
		if err := stack.MkdirAll(parentPath, 0755); err != nil {
			return err
		}
		var parent *os.Root
		parent, err = stack.OpenRoot(parentPath)
		if err != nil {
			return err
		}
		defer func() { _ = parent.Close() }()
		temp := ".goairix-clone-" + rand.Text()
		if err := parent.Mkdir(temp, 0700); err != nil {
			return err
		}
		var candidate *os.Root
		candidate, err = parent.OpenRoot(temp)
		if err != nil {
			return err
		}
		defer func() { _ = candidate.Close() }()
		defer func() {
			if _, e := parent.Lstat(temp); !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, scaffold.RemoveCandidate(parent, candidate, temp))
			}
		}()
		if s.Alias == "gateway" && m.Gateway != nil && m.Gateway.Mode == "managed" && m.Gateway.Repo == "" {
			var lock imageLock
			if _, err = readPlanLock(root, &lock); err != nil {
				return err
			}
			ref := cmp.Or(lock.Gateway, gatewayCommit)
			if err := scaffold.CloneCommit(ctx, candidate, s.Binding.Repo, "stack-gateway", ref); err != nil {
				return locale.Errorf("clone gateway at %s: %w", "克隆网关提交 %s：%w", ref, err)
			}
		} else {
			err = scaffold.CloneBranch(ctx, candidate, s.Binding.Repo, s.Binding.Branch)
		}
		if err != nil {
			return locale.Errorf("clone service %s (branch %s): %w", "克隆服务 %s（分支 %s）：%w", s.Alias, s.Binding.Branch, err)
		}
		staged[s.Path] = filepath.Join(parentPath, temp)
		pending = append(pending, checkout{s, parent, candidate, temp})
	}

	// Rebase only paths that point inside an unpublished checkout.
	rebase := func(path string) (string, error) {
		if path == "" {
			return "", nil
		}
		abs, err := canonicalPath(servicePath(root, path))
		if err != nil {
			return "", err
		}
		for target, temp := range staged {
			if rel, err := filepath.Rel(target, abs); err == nil && filepath.IsLocal(rel) {
				return filepath.Join(temp, rel), nil
			}
		}
		return path, nil
	}
	view := m
	if g := m.Gateway; g != nil && g.Mode == "managed" {
		gateway := *g
		if gateway.Path, err = rebase(g.source().Path); err != nil {
			return err
		}
		view.Gateway = &gateway
	}
	view.Services = maps.Clone(m.Services)
	for alias, s := range view.Services {
		if s.Path, err = rebase(s.Path); err != nil {
			return err
		}
		if s.EnvFile, err = rebase(s.EnvFile); err != nil {
			return err
		}
		view.Services[alias] = s
	}
	view.Backends = maps.Clone(m.Backends)
	for alias, b := range view.Backends {
		if b.TLS.CAFile, err = rebase(b.TLS.CAFile); err != nil {
			return err
		}
		view.Backends[alias] = b
	}
	if _, err := BuildPlan(root, view); err != nil {
		return err
	}
	for _, c := range pending {
		path := filepath.Clean(c.service.Binding.Path)
		target, err := cloneDestination(root, path)
		if err != nil {
			return err
		}
		if target != c.service.Path {
			return fmt.Errorf("checkout path changed: %s", path)
		}
		if err := checkOpenPath(c.parent, filepath.Dir(target)); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, target)
		if err != nil {
			return err
		}
		if err := ignoreNewService(stack, rel, true); err != nil {
			return err
		}
		if err := scaffold.PublishCandidate(c.parent, c.candidate, c.temp, filepath.Base(target)); err != nil {
			return err
		}
	}
	return nil
}
