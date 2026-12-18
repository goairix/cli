package stack

import (
	"context"
	"encoding/json"
	"errors"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const minimumGo = "go1.26.11"

// LocalSDK is a compatible installation discovered without switching toolchains.
type LocalSDK struct{ Version, Root string }

// LocalGoChoice returns the selected root. An empty selection uses the stack SDK.
type LocalGoChoice func([]LocalSDK) (string, error)

// ProxyPrompt optionally asks the interactive user for a network proxy URL before a network operation.
// probeURL is the target endpoint used to silently probe local proxies (e.g. 7890/7897) before prompting.
type ProxyPrompt func(probeURL string) (string, error)

// HasPrivateStackSDK reports whether the stack's private .go/ SDK for its target Go version is present locally.
func HasPrivateStackSDK(root string) bool {
	return HasPrivateStackSDKVersion(root, WorkspaceTargetGoVersion(root))
}

// HasPrivateStackSDKVersion reports whether <root>/.go/<goVer>.<os>-<arch> is present locally.
func HasPrivateStackSDKVersion(root, goVer string) bool {
	if goVer == "" {
		goVer = minimumGo
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	return hasGoBinary(filepath.Join(root, ".go", goVer+"."+platform))
}

func resolveProxyContext(ctx context.Context, askProxy ProxyPrompt, probeURL string) (context.Context, error) {
	if askProxy == nil {
		return ctx, nil
	}
	if scaffold.ProxyFromContext(ctx) != "" {
		return ctx, nil
	}
	raw, err := askProxy(probeURL)
	if err != nil {
		return ctx, err
	}
	proxyURL, err := scaffold.ValidateProxyURL(raw)
	if err != nil {
		return ctx, err
	}
	return scaffold.ContextWithProxy(ctx, proxyURL), nil
}

func stackGo(ctx context.Context, root string, choose LocalGoChoice) (string, error) {
	_, sdk, err := stackGoWithProxy(ctx, root, choose, nil)
	return sdk, err
}

func stackGoWithProxy(ctx context.Context, root string, choose LocalGoChoice, askProxy ProxyPrompt) (context.Context, string, error) {
	return stackGoVersionWithProxy(ctx, root, WorkspaceTargetGoVersion(root), choose, askProxy)
}

func stackGoVersionWithProxy(ctx context.Context, root, targetVer string, choose LocalGoChoice, askProxy ProxyPrompt) (context.Context, string, error) {
	root, err := canonicalPath(root)
	if err != nil {
		return ctx, "", err
	}
	if targetVer == "" {
		targetVer = minimumGo
	}
	if choose != nil {
		installed := DiscoverLocalGo(ctx, root, targetVer)
		if err := ctx.Err(); err != nil {
			return ctx, "", err
		}
		sdk, err := choose(installed)
		if err != nil {
			return ctx, "", err
		}
		if sdk != "" {
			if info, inspectErr := InspectGoSDK(ctx, sdk); inspectErr == nil {
				if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeLocal, Version: info.Version, GoRoot: info.Root}); err != nil {
					return ctx, "", err
				}
			} else {
				if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeLocal, GoRoot: sdk}); err != nil {
					return ctx, "", err
				}
			}
			return ctx, sdk, nil
		}
		if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeStack, Version: targetVer}); err != nil {
			return ctx, "", err
		}
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	r, err := os.OpenRoot(root)
	if err != nil {
		return ctx, "", err
	}
	defer func() { _ = r.Close() }()
	if err := ignoreNewService(r, ".go", true); err != nil {
		return ctx, "", err
	}
	if err := r.Mkdir(".go", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return ctx, "", err
	}
	info, err := r.Lstat(".go")
	if err != nil {
		return ctx, "", err
	}
	if !info.IsDir() {
		return ctx, "", locale.Errorf("%s must be a directory", "%s 必须是目录", filepath.Join(root, ".go"))
	}
	name := targetVer + "." + platform
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	officialURL := "https://dl.google.com/go/" + name + ext
	mirrorURL := "https://mirrors.aliyun.com/golang/" + name + ext
	urls := []string{officialURL, mirrorURL}
	if !HasPrivateStackSDKVersion(root, targetVer) && scaffold.ProxyFromContext(ctx) == "" {
		ordered, ok := orderURLsByDirectSpeed(ctx, urls)
		if ok {
			urls = ordered
		} else {
			ctx, err = resolveProxyContext(ctx, askProxy, officialURL)
			if err != nil {
				return ctx, "", err
			}
		}
	}
	release, err := resolveGoRelease(ctx, targetVer, platform)
	if err != nil {
		return ctx, "", err
	}
	sdk, err := release.installFromURLs(ctx, filepath.Join(root, ".go"), name, urls)
	if err != nil {
		return ctx, "", locale.Errorf("prepare stack SDK %s: %w", "准备 stack 工具链 %s 失败：%w", name, err)
	}
	return ctx, sdk, nil
}

// Check local installations with switching disabled so discovery itself never downloads Go.
func localGo(ctx context.Context, stack string) []LocalSDK {
	return localGoWithMin(ctx, stack, minimumGo)
}

func localGoWithMin(ctx context.Context, stack, minVer string) []LocalSDK {
	if minVer == "" {
		minVer = minimumGo
	}
	var installed []LocalSDK
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	var bins []string
	addMatches := func(pattern string, launcher bool) {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			if launcher && !version.IsValid(strings.TrimSuffix(filepath.Base(m), exe)) {
				continue
			}
			if !launcher {
				m = filepath.Join(m, "bin", "go"+exe)
			}
			bins = append(bins, m)
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) {
			bins = append(bins, filepath.Join(dir, "go"+exe))
			addMatches(filepath.Join(dir, "go1.*"+exe), true)
		}
	}
	if root := os.Getenv("GOROOT"); filepath.IsAbs(root) {
		bins = append(bins, filepath.Join(root, "bin", "go"+exe))
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		addMatches(filepath.Join(home, "sdk", "go1.*"), false)
		addMatches(filepath.Join(home, "go", "go1.*"), false)
	}
	addCache := func(dir string) {
		if filepath.IsAbs(dir) {
			addMatches(filepath.Join(dir, "golang.org", "toolchain@v0.0.1-go*."+runtime.GOOS+"-"+runtime.GOARCH), false)
		}
	}
	addCache(os.Getenv("GOMODCACHE"))
	seen := make(map[string]bool)
	locations := make(map[string]bool)
	for i := 0; i < len(bins) && ctx.Err() == nil; i++ {
		bin, err := filepath.EvalSymlinks(bins[i])
		if err != nil || seen[bin] || containsPath(stack, bin) {
			continue
		}
		seen[bin] = true
		cmd := exec.CommandContext(ctx, bin, "env", "-json", "GOVERSION", "GOROOT", "GOMODCACHE", "GOPATH")
		cmd.Dir = filepath.VolumeName(bin) + string(filepath.Separator)
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOROOT=")
		out, err := cmd.Output()
		var env struct{ GOVERSION, GOROOT, GOMODCACHE, GOPATH string }
		if err != nil || json.Unmarshal(out, &env) != nil {
			continue
		}
		if sdk, err := filepath.EvalSymlinks(env.GOROOT); err == nil && filepath.IsAbs(sdk) && !containsPath(stack, sdk) &&
			version.IsValid(env.GOVERSION) && version.Compare(env.GOVERSION, minVer) >= 0 {
			candidate := LocalSDK{env.GOVERSION, sdk}
			if !slices.Contains(installed, candidate) {
				installed = append(installed, candidate)
			}
		}
		if !locations[env.GOMODCACHE] {
			locations[env.GOMODCACHE] = true
			addCache(env.GOMODCACHE)
		}
		for _, dir := range filepath.SplitList(env.GOPATH) {
			if filepath.IsAbs(dir) && !locations[dir] {
				locations[dir] = true
				addMatches(filepath.Join(dir, "go1.*"), false)
			}
		}
	}
	return installed
}
