package stack

import (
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
				if u.Host == "" && u.User == nil && isAbsFileURLPath(u.Path) {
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

func previewService(root, alias string, binding Service, m Manifest) (ServicePlan, error) {
	path := servicePath(root, binding.Path)
	if _, err := os.Lstat(path); binding.Repo != "" && errors.Is(err, os.ErrNotExist) {
		target, err := cloneDestination(root, binding.Path)
		return ServicePlan{Alias: alias, Path: target, Binding: binding, PendingClone: true}, err
	}
	return resolveService(root, alias, binding, m)
}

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

func isAbsFileURLPath(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		// RFC 8089 file:///C:/... on Windows has a leading slash before drive letter.
		if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
			return true
		}
		return strings.HasPrefix(p, "/")
	}
	return false
}

func isRemoteRepo(repo string) bool {
	if repo == "" || filepath.IsAbs(repo) || strings.HasPrefix(repo, "/") {
		return false
	}
	if u, err := url.Parse(repo); err == nil && strings.EqualFold(u.Scheme, "file") {
		return false
	}
	return true
}

func remoteRepoProbeURL(missing []ServicePlan) string {
	for _, s := range missing {
		if !isRemoteRepo(s.Binding.Repo) {
			continue
		}
		if u, err := url.Parse(s.Binding.Repo); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
		return "https://github.com"
	}
	return ""
}

// SyncSources clones any missing repo-backed services and managed gateway without starting processes.
func SyncSources(ctx context.Context, root string) (WorkspacePlan, []string, error) {
	return SyncSourcesWithProxy(ctx, root, nil)
}

// SyncSourcesWithProxy clones any missing repo-backed services and managed gateway,
// optionally asking for a network proxy when remote repositories must be fetched.
func SyncSourcesWithProxy(ctx context.Context, root string, askProxy ProxyPrompt) (WorkspacePlan, []string, error) {
	m, err := Load(root)
	if err != nil {
		return WorkspacePlan{}, nil, err
	}
	_, plan, cloned, err := prepareServiceSourcesWithProxy(ctx, root, m, askProxy)
	return plan, cloned, err
}

func prepareServiceSources(ctx context.Context, root string, m Manifest) (WorkspacePlan, []string, error) {
	_, plan, cloned, err := prepareServiceSourcesWithProxy(ctx, root, m, nil)
	return plan, cloned, err
}

func prepareServiceSourcesWithProxy(ctx context.Context, root string, m Manifest, askProxy ProxyPrompt) (context.Context, WorkspacePlan, []string, error) {
	root, err := canonicalPath(root)
	if err != nil {
		return ctx, WorkspacePlan{}, nil, err
	}
	preview, err := PreviewPlan(root, m)
	if err != nil {
		return ctx, WorkspacePlan{}, nil, err
	}
	var missing []ServicePlan
	if preview.Gateway != nil && preview.Gateway.PendingClone {
		missing = append(missing, *preview.Gateway)
	}
	for _, s := range preview.Services {
		if s.PendingClone {
			missing = append(missing, s)
		}
	}
	if len(missing) == 0 {
		return ctx, preview, nil, nil
	}
	if probeURL := remoteRepoProbeURL(missing); probeURL != "" {
		ctx, err = resolveProxyContext(ctx, askProxy, probeURL)
		if err != nil {
			return ctx, WorkspacePlan{}, nil, err
		}
	}
	if err := checkoutMissing(ctx, root, m, missing); err != nil {
		return ctx, WorkspacePlan{}, nil, err
	}
	cloned := make([]string, 0, len(missing))
	for _, s := range missing {
		cloned = append(cloned, s.Alias)
	}
	plan, err := BuildPlan(root, m)
	return ctx, plan, cloned, err
}

func checkoutMissing(ctx context.Context, root string, m Manifest, services []ServicePlan) (err error) {
	stackRoot, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = stackRoot.Close() }()
	type checkout struct {
		service           ServicePlan
		parent, candidate *os.Root
		temp              string
	}
	var pending []checkout
	staged := map[string]string{}
	for _, s := range services {
		parentPath := filepath.Dir(filepath.Clean(s.Binding.Path))
		if err := stackRoot.MkdirAll(parentPath, 0755); err != nil {
			return err
		}
		var parent *os.Root
		parent, err = stackRoot.OpenRoot(parentPath)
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
		if s.Alias == "gateway" && m.GatewayEnabled() && m.Gateway.Repo == "" {
			if err := scaffold.CloneCommit(ctx, candidate, s.Binding.Repo, "stack-gateway", gatewayCommit); err != nil {
				return locale.Errorf("clone gateway at %s: %w", "克隆网关提交 %s：%w", gatewayCommit, err)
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
	if m.GatewayEnabled() {
		gateway := *m.Gateway
		if gateway.Path, err = rebase(m.Gateway.source().Path); err != nil {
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
		if s.OverrideFile, err = rebase(s.OverrideFile); err != nil {
			return err
		}
		view.Services[alias] = s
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
		if err := ignoreNewService(stackRoot, rel, true); err != nil {
			return err
		}
		if err := scaffold.PublishCandidate(c.parent, c.candidate, c.temp, filepath.Base(target)); err != nil {
			return err
		}
	}
	return nil
}
