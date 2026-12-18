package stack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const (
	watchPollInterval = 300 * time.Millisecond
	watchDebounce     = 250 * time.Millisecond
)

// treeFingerprint computes a deterministic digest of watched source and config files under dirs/extraFiles.
func treeFingerprint(dirs []string, extraFiles []string) string {
	h := sha256.New()
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				switch name {
				case ".git", ".goairix", ".go", ".idea", ".vscode", "var", "dist", "node_modules", "vendor", ".cache":
					return filepath.SkipDir
				}
				return nil
			}
			if !isWatchedFile(name) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			_, _ = fmt.Fprintf(h, "%s:%d:%d\n", path, info.Size(), info.ModTime().UnixNano())
			return nil
		})
	}
	for _, f := range extraFiles {
		if f == "" {
			continue
		}
		info, err := os.Stat(f)
		if err != nil {
			_, _ = fmt.Fprintf(h, "%s:missing\n", f)
			continue
		}
		_, _ = fmt.Fprintf(h, "%s:%d:%d\n", f, info.Size(), info.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func isWatchedFile(name string) bool {
	if strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".swp") || strings.HasSuffix(name, ".tmp") {
		return false
	}
	if name == ".env" || name == "go.mod" || name == "go.sum" {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".yaml", ".yml":
		return true
	}
	return false
}

// UpAndWatch starts the workspace via Up, then watches all active services and the managed gateway
// for source/config changes, rebuilding and restarting only the changed target (keeping old process on compile failure).
// On context cancellation (Ctrl+C), it gracefully stops the managed processes.
func UpAndWatch(ctx context.Context, root string, opts UpOptions, lang locale.Language, out io.Writer) error {
	return UpAndWatchConsole(ctx, root, opts, lang, nil, out, false)
}

// UpAndWatchConsole runs UpAndWatch with live colored aggregated logs and interactive hotkeys when tty is true.
func UpAndWatchConsole(ctx context.Context, root string, opts UpOptions, lang locale.Language, in io.Reader, out io.Writer, tty bool) error {
	if err := Up(ctx, root, opts, lang, out); err != nil {
		return err
	}
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		return err
	}

	type watchTarget struct {
		alias      string
		dirs       []string
		extraFiles []string
		lastHash   string
		pending    string
		pendingAt  time.Time
	}

	shouldWatch := func(alias string) bool {
		if slices.Contains(opts.Exclude, alias) {
			return false
		}
		if len(opts.Targets) > 0 && !slices.Contains(opts.Targets, alias) {
			return false
		}
		return true
	}

	var targets []*watchTarget
	for _, s := range plan.Services {
		if !shouldWatch(s.Alias) {
			continue
		}
		var extras []string
		if s.Binding.EnvFile != "" {
			extras = append(extras, filepath.Join(root, s.Binding.EnvFile))
		}
		if s.Binding.OverrideFile != "" {
			extras = append(extras, filepath.Join(root, s.Binding.OverrideFile))
		}
		wt := &watchTarget{alias: s.Alias, dirs: []string{s.Path}, extraFiles: extras}
		wt.lastHash = treeFingerprint(wt.dirs, wt.extraFiles)
		targets = append(targets, wt)
	}
	if m.GatewayEnabled() && plan.Gateway != nil && shouldWatch("gateway") {
		wt := &watchTarget{alias: "gateway", dirs: []string{plan.Gateway.Path}}
		wt.lastHash = treeFingerprint(wt.dirs, wt.extraFiles)
		targets = append(targets, wt)
	}

	names := make([]string, 0, len(targets))
	for _, wt := range targets {
		names = append(names, wt.alias)
	}

	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = Down(stopCtx, root, false, lang, out)
	}()

	runWatchLoop := func(watchCtx context.Context, onEvent func(alias string, building bool, msg string, isErr bool)) {
		ticker := time.NewTicker(watchPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case now := <-ticker.C:
				for _, wt := range targets {
					cur := treeFingerprint(wt.dirs, wt.extraFiles)
					if cur == wt.lastHash {
						wt.pending = ""
						continue
					}
					if cur != wt.pending {
						wt.pending = cur
						wt.pendingAt = now
						continue
					}
					if now.Sub(wt.pendingAt) < watchDebounce {
						continue
					}
					wt.lastHash = cur
					wt.pending = ""
					onEvent(wt.alias, true, fmt.Sprintf(lang.Text("[watch] Change detected in %s, rebuilding…", "[监听] 检测到 %s 变更，正在重新编译…"), wt.alias), false)
					if err := Restart(watchCtx, root, wt.alias, lang, io.Discard); err != nil {
						onEvent(wt.alias, false, fmt.Sprintf(lang.Text("[watch] Rebuild failed for %s: %v", "[监听] %s 重新编译失败：%v"), wt.alias, err), true)
					} else {
						onEvent(wt.alias, false, fmt.Sprintf(lang.Text("[watch] Reloaded %s", "[监听] 已重载 %s"), wt.alias), false)
					}
				}
			}
		}
	}

	if tty {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			ports, perr := ResolvePorts(root, m, plan.Services, false)
			if perr == nil {
				app := newDashApp(root, m, plan, ports, names, lang, out, int(f.Fd()), true, true)
				return app.runLoop(ctx, in, 30, func(watchCtx context.Context) {
					runWatchLoop(watchCtx, func(alias string, building bool, msg string, isErr bool) {
						app.setBuilding(alias, building)
						app.setToast(msg, isErr)
						app.appendLog(alias, msg)
						if !building {
							app.refreshStatus()
						}
					})
				})
			}
		}
	}

	writeProgress(out, lang, "Watching %s for changes (press Ctrl+C to stop)…\n", "正在监听 %s 的文件变更（按 Ctrl+C 停止）…\n", strings.Join(names, ", "))
	runWatchLoop(ctx, func(_ string, _ bool, msg string, _ bool) {
		_, _ = fmt.Fprintln(out, msg)
	})
	return nil
}

// DevOptions configures single-service host-native hot-reload execution (goairix dev).
type DevOptions struct {
	ConfigPath string
	NoWatch    bool
}

// RunSingleDev compiles and runs a single Goairix service natively with optional hot reload.
// On compile error during reload, the previous running process stays alive.
func RunSingleDev(ctx context.Context, serviceDir string, opts DevOptions, lang locale.Language, out, errOut io.Writer) error {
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
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		cfgPath = filepath.Join(dir, "configs", "config.yaml")
	} else if !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(dir, cfgPath)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		return locale.Errorf("config file not found: %s", "找不到配置文件：%s", cfgPath)
	}
	goRoot, err := ResolveServiceGo(ctx, dir)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "goairix-dev-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	binPath := filepath.Join(tmpDir, p.Name+exe)

	var outMu sync.Mutex
	if out != nil {
		out = &lockedWriter{w: out, mu: &outMu}
	}
	if errOut != nil {
		errOut = &lockedWriter{w: errOut, mu: &outMu}
	}

	var currentPID int
	stopCurrent := func() {
		if currentPID > 0 && processAlive(currentPID) {
			stopProcessGroup(currentPID, 5*time.Second)
		}
		currentPID = 0
	}
	defer stopCurrent()

	startOnce := func() error {
		goWork := resolveServiceGoWork(dir)
		stage := binPath + ".new"
		if err := buildGoBinaryWithWork(ctx, goRoot, goWork, dir, ".", stage); err != nil {
			_ = os.Remove(stage)
			return err
		}
		stopCurrent()
		if err := replaceBinary(stage, binPath); err != nil {
			_ = os.Remove(stage)
			return err
		}
		envMap, err := ParseEnvFile(filepath.Join(dir, ".env"))
		if err != nil {
			return err
		}
		envMap["GOWORK"] = goWork
		cmd := exec.Command(binPath, "-config", cfgPath)
		cmd.Dir = dir
		cmd.Stdout = out
		cmd.Stderr = errOut
		cmd.Env = mergeProcessEnv(os.Environ(), envMap)
		configureDetached(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		currentPID = cmd.Process.Pid
		go func() { _ = cmd.Wait() }()
		return nil
	}

	writeProgress(out, lang, "Starting %s (config: %s)…\n", "正在启动服务 %s（配置：%s）…\n", p.Name, cfgPath)
	if err := startOnce(); err != nil {
		return err
	}
	if opts.NoWatch {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(200 * time.Millisecond):
				if !processAlive(currentPID) {
					return nil
				}
			}
		}
	}

	writeProgress(out, lang, "Watching %s for changes (press Ctrl+C to stop)…\n", "正在监听 %s 的文件变更（按 Ctrl+C 停止）…\n", p.Name)
	extras := []string{cfgPath, filepath.Join(dir, ".env")}
	lastHash := treeFingerprint([]string{dir}, extras)
	var pending string
	var pendingAt time.Time

	ticker := time.NewTicker(watchPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			cur := treeFingerprint([]string{dir}, extras)
			if cur == lastHash {
				pending = ""
				continue
			}
			if cur != pending {
				pending = cur
				pendingAt = now
				continue
			}
			if now.Sub(pendingAt) < watchDebounce {
				continue
			}
			lastHash = cur
			pending = ""
			writeProgress(out, lang, "[dev] Change detected, rebuilding %s…\n", "[dev] 检测到变更，正在重新编译 %s…\n", p.Name)
			if err := startOnce(); err != nil {
				writeProgress(errOut, lang, "[dev] Build failed (keeping previous process): %v\n", "[dev] 编译失败（继续保留旧进程）：%v\n", err)
			} else {
				writeProgress(out, lang, "[dev] Reloaded %s (PID %d).\n", "[dev] 已重载 %s（PID %d）。\n", p.Name, currentPID)
			}
		}
	}
}

// ResolveServiceGo finds a compatible Go SDK for a standalone or stack-managed service:
// 1) .goairix.local.mk (GO_ROOT), 2) workspace .goairix/go.json, 3) .go/ or ../.go/ private SDK,
// 4) local Go >= workspace target version, 5) current go in PATH.
func ResolveServiceGo(ctx context.Context, serviceDir string) (string, error) {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	targetVer := minimumGo
	wsRoot := ""
	if foundRoot, m, ok := findWorkspaceRoot(serviceDir); ok {
		wsRoot = foundRoot
		targetVer = m.EffectiveGoVersion()
	}
	satisfiesTarget := func(goRoot string) bool {
		if !hasGoBinary(goRoot) {
			return false
		}
		if wsRoot == "" {
			return true
		}
		sdk, err := InspectGoSDK(ctx, goRoot)
		return err == nil && version.Compare(sdk.Version, targetVer) >= 0
	}
	if goRoot := readLocalToolchainGoRoot(serviceDir); satisfiesTarget(goRoot) {
		return goRoot, nil
	}
	if wsRoot != "" {
		if cfg, ok, err := LoadWorkspaceGoConfig(wsRoot); err == nil && ok {
			switch cfg.Mode {
			case GoModeLocal:
				if satisfiesTarget(cfg.GoRoot) {
					return cfg.GoRoot, nil
				}
			case GoModeStack:
				candidate := filepath.Join(wsRoot, ".go", targetVer+"."+platform)
				if hasGoBinary(candidate) {
					return candidate, nil
				}
			}
		}
	}
	bases := []string{serviceDir, filepath.Dir(serviceDir)}
	if wsRoot != "" && !slices.Contains(bases, wsRoot) {
		bases = append(bases, wsRoot)
	}
	for _, base := range bases {
		candidate := filepath.Join(base, ".go", targetVer+"."+platform)
		if hasGoBinary(candidate) {
			return candidate, nil
		}
		for _, sdk := range ListPrivateStackSDKs(ctx, base) {
			if sdk.Version != "" && version.Compare(sdk.Version, targetVer) >= 0 {
				return sdk.Root, nil
			}
		}
	}
	if installed := DiscoverLocalGo(ctx, serviceDir, targetVer); len(installed) > 0 {
		return installed[0].Root, nil
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", errors.New("go toolchain not found in PATH")
	}
	out, err := exec.CommandContext(ctx, goBin, "env", "GOROOT").Output()
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(out))
	if !hasGoBinary(root) {
		return "", fmt.Errorf("invalid GOROOT %q", root)
	}
	return root, nil
}

// WaitTCPReady is an exported helper for tests/callers to wait until a loopback port accepts connections.
func WaitTCPReady(ctx context.Context, port int, timeout time.Duration) error {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("port %d not ready within %s", port, timeout)
}
