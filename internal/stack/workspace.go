package stack

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const (
	wireToolModule         = "github.com/google/wire/cmd/wire@v0.7.0"
	golangciLintToolModule = "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.3"
)

// RunServiceGen runs wire (and buf proto lint/format/generate for grpc-server services) in serviceDir.
func RunServiceGen(ctx context.Context, serviceDir string, lang locale.Language, out io.Writer) error {
	dir, err := canonicalPath(serviceDir)
	if err != nil {
		return err
	}
	rootFS, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	p, err := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()
	if err != nil {
		return err
	}
	goRoot, err := ResolveServiceGo(ctx, dir)
	if err != nil {
		return err
	}
	goWork := resolveServiceGoWork(dir)
	env := scaffold.ApplyGoProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, goWork))
	ran := false

	// Run buf proto generation BEFORE wire so newly added/updated protobuf types exist when wire parses Go code.
	if p.Has("grpc-server") {
		apiDir := filepath.Join(dir, "api")
		if _, err := os.Stat(filepath.Join(apiDir, "buf.gen.yaml")); err == nil {
			bufBin, err := findDevTool(goRoot, "buf")
			if err != nil {
				return locale.Errorf("buf not found in PATH or GOBIN/GOPATH/bin; run `make init` or install github.com/bufbuild/buf/cmd/buf", "未找到 buf 工具，请先运行 `make init` 或安装 github.com/bufbuild/buf/cmd/buf")
			}
			bufEnv := prependToolDirsToPATH(env,
				filepath.Dir(bufBin),
				toolDirOrEmpty(goRoot, "protoc-gen-go"),
				toolDirOrEmpty(goRoot, "protoc-gen-go-grpc"),
			)
			writeProgress(out, lang, "[gen] Running buf lint/format/generate in %s/api…\n", "[gen] 正在 %s/api 中执行 buf 生成…\n", p.Name)
			for _, sub := range [][]string{{"lint"}, {"format", "-w"}, {"generate"}} {
				if err := runCommandStreaming(ctx, apiDir, bufEnv, out, bufBin, sub...); err != nil {
					return fmt.Errorf("buf %s (%s): %w", strings.Join(sub, " "), p.Name, err)
				}
			}
			ran = true
		}
	}

	if _, err := os.Stat(filepath.Join(dir, "internal", "di", "wire.go")); err == nil {
		writeProgress(out, lang, "[gen] Running wire in %s…\n", "[gen] 正在 %s 中执行 wire…\n", p.Name)
		if err := runWire(ctx, dir, goRoot, env, out); err != nil {
			return fmt.Errorf("wire (%s): %w", p.Name, err)
		}
		ran = true
	}
	if !ran {
		writeProgress(out, lang, "[gen] Nothing to generate in %s.\n", "[gen] %s 中没有需要生成的目标。\n", p.Name)
	}
	return nil
}

// RunServiceTest runs go test (including api/ for grpc-server services) with the resolved Go SDK.
func RunServiceTest(ctx context.Context, serviceDir string, lang locale.Language, out io.Writer) error {
	return runServiceTestWithWork(ctx, serviceDir, resolveServiceGoWork(serviceDir), lang, out)
}

func runServiceTestWithWork(ctx context.Context, serviceDir, goWork string, lang locale.Language, out io.Writer) error {
	dir, err := canonicalPath(serviceDir)
	if err != nil {
		return err
	}
	rootFS, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	p, err := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()
	if err != nil {
		return err
	}
	goRoot, err := ResolveServiceGo(ctx, dir)
	if err != nil {
		return err
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	goBin := filepath.Join(goRoot, "bin", "go"+exe)
	env := scaffold.ApplyGoProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, goWork))

	if p.Has("grpc-server") {
		apiDir := filepath.Join(dir, "api")
		if _, err := os.Stat(filepath.Join(apiDir, "go.mod")); err == nil {
			writeProgress(out, lang, "[test] Running go test in %s/api…\n", "[test] 正在测试 %s/api…\n", p.Name)
			if err := runCommandStreaming(ctx, apiDir, env, out, goBin, "test", "./..."); err != nil {
				return fmt.Errorf("test %s/api: %w", p.Name, err)
			}
		}
	}
	writeProgress(out, lang, "[test] Running go test in %s…\n", "[test] 正在测试 %s…\n", p.Name)
	if err := runCommandStreaming(ctx, dir, env, out, goBin, "test", "./..."); err != nil {
		return fmt.Errorf("test %s: %w", p.Name, err)
	}
	return nil
}

// RunServiceLint runs golangci-lint in serviceDir with the resolved Go SDK.
func RunServiceLint(ctx context.Context, serviceDir string, lang locale.Language, out io.Writer) error {
	return runServiceLintWithWork(ctx, serviceDir, resolveServiceGoWork(serviceDir), lang, out)
}

func runServiceLintWithWork(ctx context.Context, serviceDir, goWork string, lang locale.Language, out io.Writer) error {
	dir, err := canonicalPath(serviceDir)
	if err != nil {
		return err
	}
	rootFS, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	p, err := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()
	if err != nil {
		return err
	}
	goRoot, err := ResolveServiceGo(ctx, dir)
	if err != nil {
		return err
	}
	env := scaffold.ApplyGoProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, goWork))
	writeProgress(out, lang, "[lint] Running golangci-lint in %s…\n", "[lint] 正在检查 %s…\n", p.Name)
	if err := runGolangciLint(ctx, dir, goRoot, env, out); err != nil {
		return fmt.Errorf("lint %s: %w", p.Name, err)
	}
	return nil
}

// WorkspaceRun executes action ("test", "lint", or "gen") across all or selected workspace services.
func WorkspaceRun(ctx context.Context, root, action string, targets []string, lang locale.Language, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	ctx = scaffold.ContextWithGoProxy(ctx, m.GoProxy)
	for _, t := range targets {
		if _, ok := m.Services[t]; !ok {
			return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", t)
		}
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		return err
	}
	var selected []ServicePlan
	for _, s := range plan.Services {
		if len(targets) == 0 || slices.Contains(targets, s.Alias) {
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		writeProgress(out, lang, "No services registered in workspace %s.\n", "工作区 %s 中尚未登记服务。\n", m.Name)
		return nil
	}
	var failed []string
	for _, s := range selected {
		writeProgress(out, lang, "==> %s (%s)\n", "==> %s（%s）\n", s.Alias, s.Binding.Path)
		svcGoWork := ResolveServiceStackGoWork(root, s.Binding)
		var runErr error
		switch action {
		case "test":
			runErr = runServiceTestWithWork(ctx, s.Path, svcGoWork, lang, out)
		case "lint":
			runErr = runServiceLintWithWork(ctx, s.Path, svcGoWork, lang, out)
		case "gen":
			runErr = RunServiceGen(ctx, s.Path, lang, out)
		default:
			return fmt.Errorf("unknown workspace action %q", action)
		}
		if runErr != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", s.Alias, runErr))
		}
	}
	if len(failed) > 0 {
		return locale.Errorf("stack %s failed for %d service(s):\n  %s", "stack %s 有 %d 个服务失败：\n  %s", action, len(failed), strings.Join(failed, "\n  "))
	}
	writeProgress(out, lang, "stack %s passed for %d service(s).\n", "stack %s 已全部通过（共 %d 个服务）。\n", action, len(selected))
	return nil
}

// TryRunWire runs `wire ./internal/di` if internal/di/wire.go exists.
// Returns (ran, err). Uses the local wire binary when built with a compatible Go version,
// otherwise falls back to `go run github.com/google/wire/cmd/wire@v0.7.0`.
func TryRunWire(ctx context.Context, serviceDir string, out io.Writer) (bool, error) {
	dir, err := canonicalPath(serviceDir)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "di", "wire.go")); err != nil {
		return false, nil
	}
	goRoot, err := ResolveServiceGo(ctx, dir)
	if err != nil {
		return false, nil
	}
	env := scaffold.ApplyGoProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, resolveServiceGoWork(dir)))
	if err := runWire(ctx, dir, goRoot, env, out); err != nil {
		return true, err
	}
	return true, nil
}

func isToolBuiltForCurrentGo(binPath string) bool {
	info, err := buildinfo.ReadFile(binPath)
	if err != nil || !version.IsValid(info.GoVersion) {
		return true
	}
	return version.Compare(info.GoVersion, minimumGo) >= 0
}

func runWire(ctx context.Context, dir, goRoot string, env []string, out io.Writer) error {
	if wireBin, err := findDevTool(goRoot, "wire"); err == nil && isToolBuiltForCurrentGo(wireBin) {
		return runCommandStreaming(ctx, dir, env, out, wireBin, "./internal/di")
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	goBin := filepath.Join(goRoot, "bin", "go"+exe)
	return runCommandStreaming(ctx, dir, env, out, goBin, "run", wireToolModule, "./internal/di")
}

func runGolangciLint(ctx context.Context, dir, goRoot string, env []string, out io.Writer) error {
	if lintBin, err := findDevTool(goRoot, "golangci-lint"); err == nil && isToolBuiltForCurrentGo(lintBin) {
		return runCommandStreaming(ctx, dir, env, out, lintBin, "run", "./...")
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	goBin := filepath.Join(goRoot, "bin", "go"+exe)
	return runCommandStreaming(ctx, dir, env, out, goBin, "run", golangciLintToolModule, "run", "./...")
}

func findDevTool(goRoot, name string) (string, error) {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	var dirs []string
	if gobin := os.Getenv("GOBIN"); gobin != "" {
		dirs = append(dirs, gobin)
	}
	goBin := filepath.Join(goRoot, "bin", "go"+exe)
	if out, err := exec.Command(goBin, "env", "GOBIN", "GOPATH").Output(); err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
			dirs = append(dirs, strings.TrimSpace(lines[0]))
		}
		if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
			for _, gp := range filepath.SplitList(strings.TrimSpace(lines[1])) {
				dirs = append(dirs, filepath.Join(gp, "bin"))
			}
		}
	}
	for _, d := range dirs {
		candidate := filepath.Join(d, name+exe)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	if cached := findCachedGoairixTool(goRoot, name); cached != "" {
		return cached, nil
	}
	return "", errors.New("tool not found: " + name)
}

func toolDirOrEmpty(goRoot, name string) string {
	if p, err := findDevTool(goRoot, name); err == nil {
		return filepath.Dir(p)
	}
	return ""
}

func prependToolDirsToPATH(env []string, extraDirs ...string) []string {
	var valid []string
	for _, d := range extraDirs {
		if d != "" && !slices.Contains(valid, d) {
			valid = append(valid, d)
		}
	}
	if len(valid) == 0 {
		return env
	}
	prefix := strings.Join(valid, string(os.PathListSeparator))
	out := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "PATH") {
			out = append(out, k+"="+prefix+string(os.PathListSeparator)+v)
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "PATH="+prefix)
	}
	return out
}

// findCachedGoairixTool searches the tool cache populated by `goairix new` / `goairix add`
// (<GOAIRIX_TOOL_CACHE|~/.cache/goairix/tools>/<goversion>/<os>-<arch>/<hash>/<tool>/<tool>[.exe]).
func findCachedGoairixTool(goRoot, name string) string {
	cacheRoot := strings.TrimSpace(os.Getenv("GOAIRIX_TOOL_CACHE"))
	if cacheRoot == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
			cacheRoot = filepath.Join(xdg, "goairix", "tools")
		} else if home, err := os.UserHomeDir(); err == nil {
			cacheRoot = filepath.Join(home, ".cache", "goairix", "tools")
		}
	}
	if cacheRoot == "" {
		return ""
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	var goversion string
	if goRoot != "" {
		goBin := filepath.Join(goRoot, "bin", "go"+exe)
		if out, err := exec.Command(goBin, "env", "GOVERSION").Output(); err == nil {
			goversion = strings.TrimSpace(string(out))
		}
	}
	var patterns []string
	if goversion != "" {
		patterns = append(patterns, filepath.Join(cacheRoot, goversion, platform, "*", name, name+exe))
	}
	patterns = append(patterns, filepath.Join(cacheRoot, "*", platform, "*", name, name+exe))

	var bestPath string
	var bestTime int64
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || info.IsDir() {
				continue
			}
			mt := info.ModTime().UnixNano()
			if bestPath == "" || mt > bestTime {
				bestPath = m
				bestTime = mt
			}
		}
		if bestPath != "" {
			return bestPath
		}
	}
	return ""
}

func runCommandStreaming(ctx context.Context, dir string, env []string, out io.Writer, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	if out != nil {
		cmd.Stdout = out
		cmd.Stderr = out
	}
	return cmd.Run()
}
