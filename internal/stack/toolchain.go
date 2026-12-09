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
)

const minimumGo = "go1.26.11"

// LocalSDK is a compatible installation discovered without switching toolchains.
type LocalSDK struct{ Version, Root string }

// LocalGoChoice returns the selected root. An empty selection uses the stack SDK.
type LocalGoChoice func([]LocalSDK) (string, error)

func stackGo(ctx context.Context, root string, choose LocalGoChoice) (string, error) {
	root, err := canonicalPath(root)
	if err != nil {
		return "", err
	}
	if choose != nil {
		installed := localGo(ctx, root)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		sdk, err := choose(installed)
		if err != nil {
			return "", err
		}
		if sdk != "" {
			return sdk, nil
		}
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	release, ok := goReleases[platform]
	if !ok {
		return "", locale.Errorf("no stack Go SDK for %s", "没有适用于 %s 的 stack Go 工具链", platform)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	if err := ignoreNewService(r, ".go", true); err != nil {
		return "", err
	}
	if err := r.Mkdir(".go", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := r.Lstat(".go")
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", locale.Errorf("%s must be a directory", "%s 必须是目录", filepath.Join(root, ".go"))
	}
	name := minimumGo + "." + platform
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	sdk, err := release.install(ctx, filepath.Join(root, ".go"), name, "https://dl.google.com/go/"+name+ext)
	if err != nil {
		return "", locale.Errorf("prepare stack SDK %s: %w", "准备 stack 工具链 %s 失败：%w", name, err)
	}
	return sdk, nil
}

// Check local installations with switching disabled so discovery itself never downloads Go.
func localGo(ctx context.Context, stack string) []LocalSDK {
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
			version.IsValid(env.GOVERSION) && version.Compare(env.GOVERSION, minimumGo) >= 0 {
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
