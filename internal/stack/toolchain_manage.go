package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
)

const workspaceGoConfigFile = "go.json"

// WorkspaceGoMode describes how a workspace resolves its Go SDK on this machine.
const (
	GoModeStack  = "stack"  // workspace-private .go/ SDK matching goVersion
	GoModeLocal  = "local"  // explicit machine-local GOROOT path
	GoModeSystem = "system" // system Go from PATH
)

// WorkspaceGoConfig stores the machine-local Go SDK choice under .goairix/go.json (gitignored).
type WorkspaceGoConfig struct {
	Mode    string `json:"mode"`              // stack | local | system
	Version string `json:"version,omitempty"` // e.g. go1.26.11
	GoRoot  string `json:"goRoot,omitempty"`  // absolute GOROOT when mode == local
}

// PrivateSDK describes one Go SDK installed inside the workspace's .go/ directory.
type PrivateSDK struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Root    string `json:"root"`
	Active  bool   `json:"active"`
}

// ServiceGoBinding summarizes how one service's .goairix.local.mk binds its Go SDK.
type ServiceGoBinding struct {
	Alias  string `json:"alias"`
	Path   string `json:"path"`
	GoRoot string `json:"go_root,omitempty"`
}

// GoStatusReport is the structured result of `goairix stack go [status]`.
type GoStatusReport struct {
	Workspace     string             `json:"workspace"`
	Root          string             `json:"root"`
	TargetVersion string             `json:"target_version"`
	Mode          string             `json:"mode"` // stack | local | system | auto
	ActiveVersion string             `json:"active_version,omitempty"`
	ActiveRoot    string             `json:"active_root,omitempty"`
	Ready         bool               `json:"ready"`
	Warning       string             `json:"warning,omitempty"`
	PrivateSDKs   []PrivateSDK       `json:"private_sdks,omitempty"`
	Services      []ServiceGoBinding `json:"services,omitempty"`
}

// GoListReport is the structured result of `goairix stack go list`.
type GoListReport struct {
	TargetVersion string       `json:"target_version"`
	ActiveRoot    string       `json:"active_root,omitempty"`
	PrivateSDKs   []PrivateSDK `json:"private_sdks,omitempty"`
	LocalSDKs     []LocalSDK   `json:"local_sdks,omitempty"`
}

// GoEnvReport is the structured result of `goairix stack go env`.
type GoEnvReport struct {
	Version     string `json:"version"`
	GoRoot      string `json:"goroot"`
	BinDir      string `json:"bin_dir"`
	GoToolchain string `json:"gotoolchain"`
}

func goExeName() string {
	if runtime.GOOS == "windows" {
		return "go.exe"
	}
	return "go"
}

func hasGoBinary(goRoot string) bool {
	if strings.TrimSpace(goRoot) == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(goRoot, "bin", goExeName()))
	return err == nil
}

// LoadWorkspaceGoConfig reads the machine-local Go SDK preference from <root>/.goairix/go.json.
func LoadWorkspaceGoConfig(root string) (WorkspaceGoConfig, bool, error) {
	b, err := os.ReadFile(filepath.Join(root, ".goairix", workspaceGoConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return WorkspaceGoConfig{}, false, nil
	}
	if err != nil {
		return WorkspaceGoConfig{}, false, err
	}
	var cfg WorkspaceGoConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return WorkspaceGoConfig{}, false, fmt.Errorf("invalid .goairix/%s: %w", workspaceGoConfigFile, err)
	}
	cfg.Mode = strings.TrimSpace(cfg.Mode)
	cfg.Version = strings.TrimSpace(cfg.Version)
	cfg.GoRoot = strings.TrimSpace(cfg.GoRoot)
	return cfg, cfg.Mode != "", nil
}

// SaveWorkspaceGoConfig persists the machine-local Go SDK preference under <root>/.goairix/go.json.
func SaveWorkspaceGoConfig(root string, cfg WorkspaceGoConfig) error {
	dir := filepath.Join(root, ".goairix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := filepath.Join(dir, workspaceGoConfigFile+".tmp")
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return renamePIDFile(tmp, filepath.Join(dir, workspaceGoConfigFile))
}

// HasConfiguredWorkspaceGo reports whether the workspace already has an explicit valid Go selection
// in .goairix/go.json that still satisfies goairix.stack.yaml's goVersion, so interactive commands
// do not need to prompt again unless the team bumped goVersion beyond the saved SDK.
func HasConfiguredWorkspaceGo(root string) bool {
	cfg, ok, err := LoadWorkspaceGoConfig(root)
	if err != nil || !ok {
		return false
	}
	targetVer := WorkspaceTargetGoVersion(root)
	switch cfg.Mode {
	case GoModeStack:
		return true
	case GoModeLocal:
		if !hasGoBinary(cfg.GoRoot) {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		sdk, err := InspectGoSDK(ctx, cfg.GoRoot)
		if err != nil {
			return false
		}
		return version.Compare(sdk.Version, targetVer) >= 0
	case GoModeSystem:
		goBin, err := exec.LookPath("go")
		if err != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		sdk, err := InspectGoSDK(ctx, goBin)
		if err != nil {
			return false
		}
		return version.Compare(sdk.Version, targetVer) >= 0
	default:
		return false
	}
}

// findWorkspaceRoot walks upward from dir (up to 8 levels) to locate an enclosing goairix.stack.yaml.
func findWorkspaceRoot(dir string) (string, Manifest, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", Manifest{}, false
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", Manifest{}, false
	}
	for range 8 {
		if m, err := Load(cur); err == nil {
			return cur, m, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", Manifest{}, false
}

// WorkspaceTargetGoVersion returns the workspace's target Go version (with "go" prefix)
// from goairix.stack.yaml (checking root or any enclosing workspace directory),
// falling back to minimumGo when root is not inside a stack workspace.
func WorkspaceTargetGoVersion(root string) string {
	if _, m, ok := findWorkspaceRoot(root); ok {
		return m.EffectiveGoVersion()
	}
	return minimumGo
}

// DiscoverLocalGo scans compatible local Go SDKs >= minVer (empty defaults to minimumGo),
// ordering exact matches to minVer first and newer versions ahead of older ones.
func DiscoverLocalGo(ctx context.Context, root, minVer string) []LocalSDK {
	if minVer == "" {
		minVer = minimumGo
	}
	found := localGoWithMin(ctx, root, minVer)
	slices.SortFunc(found, func(a, b LocalSDK) int {
		aExact := a.Version == minVer
		bExact := b.Version == minVer
		if aExact != bExact {
			if aExact {
				return -1
			}
			return 1
		}
		if c := version.Compare(b.Version, a.Version); c != 0 {
			return c
		}
		return strings.Compare(a.Root, b.Root)
	})
	return found
}

// InspectGoSDK validates a GOROOT directory (or bin/go path) and returns its actual GOVERSION and canonical GOROOT.
func InspectGoSDK(ctx context.Context, pathOrRoot string) (LocalSDK, error) {
	p := strings.TrimSpace(pathOrRoot)
	if p == "" {
		return LocalSDK{}, locale.Errorf("empty Go SDK path", "Go SDK 路径不能为空")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return LocalSDK{}, err
	}
	goBin := filepath.Join(abs, "bin", goExeName())
	if !hasGoBinary(abs) {
		// Also accept direct path to bin/go.
		if info, statErr := os.Stat(abs); statErr == nil && !info.IsDir() {
			goBin = abs
		} else {
			return LocalSDK{}, locale.Errorf("Go executable not found under %s", "在 %s 下未找到 Go 可执行文件", abs)
		}
	}
	cmd := exec.CommandContext(ctx, goBin, "env", "-json", "GOVERSION", "GOROOT")
	cmd.Dir = filepath.VolumeName(goBin) + string(filepath.Separator)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOROOT=")
	out, err := cmd.Output()
	if err != nil {
		return LocalSDK{}, locale.Errorf("failed to inspect Go SDK at %s: %w", "检查 %s 处的 Go SDK 失败：%w", abs, err)
	}
	var env struct{ GOVERSION, GOROOT string }
	if err := json.Unmarshal(out, &env); err != nil || !version.IsValid(env.GOVERSION) || !hasGoBinary(env.GOROOT) {
		return LocalSDK{}, locale.Errorf("invalid Go SDK at %s", "%s 不是有效的 Go SDK", abs)
	}
	canon, err := filepath.EvalSymlinks(env.GOROOT)
	if err != nil {
		canon = env.GOROOT
	}
	return LocalSDK{Version: env.GOVERSION, Root: canon}, nil
}

// ListPrivateStackSDKs enumerates Go SDKs installed under <root>/.go/.
func ListPrivateStackSDKs(ctx context.Context, root string) []PrivateSDK {
	goDir := filepath.Join(root, ".go")
	entries, err := os.ReadDir(goDir)
	if err != nil {
		return nil
	}
	var out []PrivateSDK
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(goDir, e.Name())
		if !hasGoBinary(dir) {
			continue
		}
		ver := ""
		if sdk, err := InspectGoSDK(ctx, dir); err == nil {
			ver = sdk.Version
		} else if prefix, _, ok := strings.Cut(e.Name(), "."); ok && version.IsValid(prefix) {
			ver = prefix
		}
		out = append(out, PrivateSDK{
			Name:    e.Name(),
			Version: ver,
			Root:    dir,
		})
	}
	slices.SortFunc(out, func(a, b PrivateSDK) int {
		if a.Version != "" && b.Version != "" {
			if c := version.Compare(b.Version, a.Version); c != 0 {
				return c
			}
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// InstallWorkspaceGo downloads and verifies the requested Go version (defaulting to goairix.stack.yaml goVersion)
// into <root>/.go/ without altering existing manifest bindings unless requested by UseWorkspaceGo.
func InstallWorkspaceGo(ctx context.Context, root, rawVer string, askProxy ProxyPrompt) (LocalSDK, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return LocalSDK{}, err
	}
	m, err := Load(root)
	if err != nil {
		return LocalSDK{}, err
	}
	targetVer := m.EffectiveGoVersion()
	if strings.TrimSpace(rawVer) != "" {
		norm, err := NormalizeGoVersion(rawVer)
		if err != nil {
			return LocalSDK{}, err
		}
		targetVer = "go" + norm
	}
	_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
	if err != nil {
		return LocalSDK{}, err
	}
	return InspectGoSDK(ctx, sdkRoot)
}

// UseWorkspaceGo switches the workspace Go SDK to one of:
// - "stack": workspace-private .go/ SDK matching goVersion (installing if missing)
// - "system": system Go from PATH (clears per-service .goairix.local.mk pins)
// - "<version>" (e.g. "1.26.12" / "go1.26.12"): sets goVersion in goairix.stack.yaml, ensures .go/ SDK, switches to it
// - "<path>": binds an explicit local GOROOT directory >= target goVersion
// After switching, it syncs .goairix.local.mk across all checked-out services in the workspace.
func UseWorkspaceGo(ctx context.Context, root, spec string, askProxy ProxyPrompt) (GoStatusReport, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return GoStatusReport{}, err
	}
	m, err := Load(root)
	if err != nil {
		return GoStatusReport{}, err
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return GoStatusReport{}, locale.Errorf("expected version, stack, system, or Go SDK path", "请指定 Go 版本号、stack、system 或本机 Go SDK 路径")
	}

	switch strings.ToLower(spec) {
	case GoModeStack:
		targetVer := m.EffectiveGoVersion()
		_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
		if err != nil {
			return GoStatusReport{}, err
		}
		if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeStack, Version: targetVer}); err != nil {
			return GoStatusReport{}, err
		}
		if err := SyncServiceLocalGoConfigs(root, sdkRoot); err != nil {
			return GoStatusReport{}, err
		}
		return CollectWorkspaceGoStatus(ctx, root)

	case GoModeSystem:
		if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeSystem}); err != nil {
			return GoStatusReport{}, err
		}
		if err := SyncServiceLocalGoConfigs(root, ""); err != nil {
			return GoStatusReport{}, err
		}
		return CollectWorkspaceGoStatus(ctx, root)
	}

	// Check if spec looks like a Go version (e.g. 1.26.12 or go1.26.12) rather than a filesystem path.
	if !strings.ContainsAny(spec, `/\`) && !strings.HasPrefix(spec, ".") && !strings.HasPrefix(spec, "~") {
		if norm, err := NormalizeGoVersion(spec); err == nil && norm != "" {
			targetVer := "go" + norm
			// Resolve/prepare the requested SDK BEFORE mutating goairix.stack.yaml so an unknown
			// version or download failure never leaves the manifest dirty.
			var chosenRoot string
			var mode string
			var chosenVer string
			if HasPrivateStackSDKVersion(root, targetVer) {
				_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
				if err != nil {
					return GoStatusReport{}, err
				}
				chosenRoot = sdkRoot
				mode = GoModeStack
				chosenVer = targetVer
			} else {
				for _, sdk := range DiscoverLocalGo(ctx, root, targetVer) {
					if sdk.Version == targetVer {
						chosenRoot = sdk.Root
						mode = GoModeLocal
						chosenVer = sdk.Version
						break
					}
				}
				if chosenRoot == "" {
					_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
					if err != nil {
						return GoStatusReport{}, err
					}
					chosenRoot = sdkRoot
					mode = GoModeStack
					chosenVer = targetVer
				}
			}
			// Update goVersion in goairix.stack.yaml only after the SDK is verified/ready.
			if m.GoVersion != norm {
				m.GoVersion = norm
				if err := saveManifest(root, m); err != nil {
					return GoStatusReport{}, err
				}
			}
			cfg := WorkspaceGoConfig{Mode: mode, Version: chosenVer}
			if mode == GoModeLocal {
				cfg.GoRoot = chosenRoot
			}
			if err := SaveWorkspaceGoConfig(root, cfg); err != nil {
				return GoStatusReport{}, err
			}
			if err := SyncServiceLocalGoConfigs(root, chosenRoot); err != nil {
				return GoStatusReport{}, err
			}
			_, _, _ = SyncWorkspaceGoWork(root)
			return CollectWorkspaceGoStatus(ctx, root)
		}
		// If it looks like a version below minimumGo, return that specific error instead of path-not-found.
		cand := strings.TrimPrefix(spec, "go")
		if version.IsValid("go" + cand) {
			_, err := NormalizeGoVersion(spec)
			return GoStatusReport{}, err
		}
	}

	// Treat spec as a local Go SDK path.
	sdk, err := InspectGoSDK(ctx, spec)
	if err != nil {
		return GoStatusReport{}, err
	}
	targetVer := m.EffectiveGoVersion()
	if version.Compare(sdk.Version, targetVer) < 0 {
		return GoStatusReport{}, locale.Errorf(
			"Go SDK %s (%s) is below workspace goVersion %s",
			"Go SDK %s（%s）低于工作区要求的版本 %s",
			sdk.Root, sdk.Version, targetVer,
		)
	}
	if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{
		Mode:    GoModeLocal,
		Version: sdk.Version,
		GoRoot:  sdk.Root,
	}); err != nil {
		return GoStatusReport{}, err
	}
	if err := SyncServiceLocalGoConfigs(root, sdk.Root); err != nil {
		return GoStatusReport{}, err
	}
	return CollectWorkspaceGoStatus(ctx, root)
}

func saveManifest(root string, m Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := marshalYAML2(m)
	if err != nil {
		return err
	}
	sr, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = sr.Close() }()
	prev, err := regularFile(sr, ManifestFile)
	if err != nil {
		return err
	}
	return replaceFile(sr, ManifestFile, prev, b, 0644)
}

// SyncServiceLocalGoConfigs writes (or clears when goRoot == "") .goairix.local.mk
// across all checked-out services in the workspace so `make` and `goairix` stay aligned.
func SyncServiceLocalGoConfigs(root, goRoot string) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	if strings.TrimSpace(goRoot) != "" {
		if canon, err := canonicalPath(goRoot); err == nil {
			goRoot = canon
		}
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return err
	}
	goCacheDir := filepath.Join(root, ".go")
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		mkPath := filepath.Join(s.Path, ".goairix.local.mk")
		if strings.TrimSpace(goRoot) == "" {
			if err := os.Remove(mkPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		value := filepath.ToSlash(goRoot)
		if containsPath(goCacheDir, goRoot) {
			if rel, err := filepath.Rel(s.Path, goRoot); err == nil {
				value = "$(CURDIR)/" + filepath.ToSlash(rel)
			}
		}
		content := "# Generated by goairix for this machine. Do not commit.\nGO_ROOT := " + value + "\n"
		if err := os.WriteFile(mkPath, []byte(content), 0600); err != nil {
			return err
		}
	}
	return nil
}

// CleanWorkspaceGo removes unused private Go SDK directories under <root>/.go/.
// When all is false, the active private SDK matching the workspace's target version is preserved.
func CleanWorkspaceGo(ctx context.Context, root string, all bool) ([]string, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return nil, err
	}
	status, err := CollectWorkspaceGoStatus(ctx, root)
	if err != nil {
		return nil, err
	}
	activeRoot := status.ActiveRoot
	sdks := ListPrivateStackSDKs(ctx, root)
	var removed []string
	for _, sdk := range sdks {
		if !all && activeRoot != "" && SameCleanPath(sdk.Root, activeRoot) {
			continue
		}
		if err := os.RemoveAll(sdk.Root); err != nil {
			return removed, err
		}
		_ = os.Remove(sdk.Root + ".dirhash")
		removed = append(removed, sdk.Name)
	}
	if len(removed) > 0 {
		// Remove any stale .goairix.local.mk pointing to a deleted workspace-private SDK.
		goCacheDir := filepath.Join(root, ".go")
		if m, err := Load(root); err == nil {
			if plan, err := PreviewPlan(root, m); err == nil {
				for _, s := range plan.Services {
					if s.PendingClone {
						continue
					}
					bound := readLocalToolchainGoRoot(s.Path)
					if bound != "" && containsPath(goCacheDir, bound) && !hasGoBinary(bound) {
						_ = os.Remove(filepath.Join(s.Path, ".goairix.local.mk"))
					}
				}
			}
		}
	}
	return removed, nil
}

// SameCleanPath reports whether a and b refer to the same path after resolving symlinks when possible.
func SameCleanPath(a, b string) bool {
	ca, err1 := filepath.EvalSymlinks(a)
	cb, err2 := filepath.EvalSymlinks(b)
	if err1 == nil && err2 == nil {
		return filepath.Clean(ca) == filepath.Clean(cb)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// CollectWorkspaceGoStatus inspects the workspace's target Go version, active SDK, private SDKs,
// and per-service .goairix.local.mk bindings without triggering any downloads.
func CollectWorkspaceGoStatus(ctx context.Context, root string) (GoStatusReport, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return GoStatusReport{}, err
	}
	m, err := Load(root)
	if err != nil {
		return GoStatusReport{}, err
	}
	targetVer := m.EffectiveGoVersion()
	rep := GoStatusReport{
		Workspace:     m.Name,
		Root:          root,
		TargetVersion: targetVer,
		Mode:          "auto",
	}

	cfg, hasCfg, _ := LoadWorkspaceGoConfig(root)
	if hasCfg {
		rep.Mode = cfg.Mode
	}

	platform := runtime.GOOS + "-" + runtime.GOARCH
	privateTarget := filepath.Join(root, ".go", targetVer+"."+platform)

	switch rep.Mode {
	case GoModeStack:
		if hasGoBinary(privateTarget) {
			rep.ActiveRoot = privateTarget
			rep.Ready = true
		} else {
			rep.Warning = fmt.Sprintf("workspace private Go SDK (%s) is not downloaded yet; run `goairix stack sync` or `goairix stack go install`", targetVer)
		}
	case GoModeLocal:
		if hasGoBinary(cfg.GoRoot) {
			rep.ActiveRoot = cfg.GoRoot
			if sdk, err := InspectGoSDK(ctx, cfg.GoRoot); err == nil {
				rep.ActiveVersion = sdk.Version
				rep.Ready = version.Compare(sdk.Version, targetVer) >= 0
				if !rep.Ready {
					rep.Warning = fmt.Sprintf("configured local Go SDK %s (%s) is below workspace goVersion %s; run `goairix stack sync` or `goairix stack go use %s`", sdk.Version, cfg.GoRoot, targetVer, strings.TrimPrefix(targetVer, "go"))
				}
			}
		} else {
			rep.Warning = fmt.Sprintf("configured local Go SDK path %q no longer exists; run `goairix stack sync` or `goairix stack go use stack`", cfg.GoRoot)
		}
	case GoModeSystem:
		if goBin, err := exec.LookPath("go"); err == nil {
			if sdk, err := InspectGoSDK(ctx, goBin); err == nil {
				rep.ActiveRoot = sdk.Root
				rep.ActiveVersion = sdk.Version
				rep.Ready = version.Compare(sdk.Version, targetVer) >= 0
			}
		}
		if !rep.Ready {
			rep.Warning = fmt.Sprintf("system Go in PATH does not satisfy workspace goVersion %s; run `goairix stack go use stack`", targetVer)
		}
	default:
		// Auto resolution (read-only, no download).
		if hasGoBinary(privateTarget) {
			rep.ActiveRoot = privateTarget
			rep.Ready = true
		} else if installed := DiscoverLocalGo(ctx, root, targetVer); len(installed) > 0 {
			rep.ActiveRoot = installed[0].Root
			rep.ActiveVersion = installed[0].Version
			rep.Ready = true
		} else {
			rep.Warning = fmt.Sprintf("no compatible Go SDK (>= %s) found locally; run `goairix stack sync` or `goairix stack go install`", targetVer)
		}
	}

	if rep.ActiveRoot != "" && rep.ActiveVersion == "" {
		if sdk, err := InspectGoSDK(ctx, rep.ActiveRoot); err == nil {
			rep.ActiveVersion = sdk.Version
		}
	}

	privateSDKs := ListPrivateStackSDKs(ctx, root)
	for i := range privateSDKs {
		if rep.ActiveRoot != "" && SameCleanPath(privateSDKs[i].Root, rep.ActiveRoot) {
			privateSDKs[i].Active = true
		}
	}
	rep.PrivateSDKs = privateSDKs

	if plan, err := PreviewPlan(root, m); err == nil {
		for _, s := range plan.Services {
			if s.PendingClone {
				continue
			}
			rep.Services = append(rep.Services, ServiceGoBinding{
				Alias:  s.Alias,
				Path:   s.Path,
				GoRoot: readLocalToolchainGoRoot(s.Path),
			})
		}
	}
	return rep, nil
}

// ListWorkspaceGoSDKs returns both workspace-private .go/ SDKs and compatible local SDKs.
func ListWorkspaceGoSDKs(ctx context.Context, root string) (GoListReport, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return GoListReport{}, err
	}
	status, err := CollectWorkspaceGoStatus(ctx, root)
	if err != nil {
		return GoListReport{}, err
	}
	return GoListReport{
		TargetVersion: status.TargetVersion,
		ActiveRoot:    status.ActiveRoot,
		PrivateSDKs:   status.PrivateSDKs,
		LocalSDKs:     DiscoverLocalGo(ctx, root, status.TargetVersion),
	}, nil
}

// ResolveWorkspaceGoEnv returns GOROOT, bin directory, version, and GOTOOLCHAIN for the workspace's active Go SDK.
func ResolveWorkspaceGoEnv(ctx context.Context, root string) (GoEnvReport, error) {
	status, err := CollectWorkspaceGoStatus(ctx, root)
	if err != nil {
		return GoEnvReport{}, err
	}
	if !status.Ready || status.ActiveRoot == "" {
		if status.Warning != "" {
			return GoEnvReport{}, locale.Errorf(
				"workspace Go SDK (%s) is not ready: %s",
				"工作区 Go SDK（%s）尚未就绪：%s",
				status.TargetVersion, status.Warning,
			)
		}
		return GoEnvReport{}, locale.Errorf(
			"workspace Go SDK (%s) is not installed yet; run `goairix stack sync` or `goairix stack go install`",
			"工作区 Go SDK（%s）尚未就绪，请先运行 `goairix stack sync` 或 `goairix stack go install`",
			status.TargetVersion,
		)
	}
	return GoEnvReport{
		Version:     status.ActiveVersion,
		GoRoot:      status.ActiveRoot,
		BinDir:      filepath.Join(status.ActiveRoot, "bin"),
		GoToolchain: "local",
	}, nil
}

// EnsureWorkspaceGoSynced aligns the machine-local Go SDK and every service's .goairix.local.mk
// with goairix.stack.yaml's goVersion. Designed for fresh `git clone` onboarding and `git pull`
// after a team bumps goVersion:
// - If .goairix/go.json already satisfies goVersion, it only syncs .goairix.local.mk for any newly cloned services.
// - If unconfigured (fresh clone) or outdated after a goVersion bump, it prompts on TTY (when choose != nil)
//   or automatically reuses a compatible local SDK / installs .go/<targetVer> non-interactively.
func EnsureWorkspaceGoSynced(ctx context.Context, root string, choose LocalGoChoice, askProxy ProxyPrompt) (GoStatusReport, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return GoStatusReport{}, err
	}
	status, err := CollectWorkspaceGoStatus(ctx, root)
	if err != nil {
		return GoStatusReport{}, err
	}
	cfg, hasCfg, _ := LoadWorkspaceGoConfig(root)

	// Already explicitly configured and satisfies workspace goVersion: only refresh service bindings.
	if hasCfg && status.Ready {
		if cfg.Mode == GoModeSystem {
			if err := SyncServiceLocalGoConfigs(root, ""); err != nil {
				return GoStatusReport{}, err
			}
		} else if status.ActiveRoot != "" {
			if err := SyncServiceLocalGoConfigs(root, status.ActiveRoot); err != nil {
				return GoStatusReport{}, err
			}
		}
		return CollectWorkspaceGoStatus(ctx, root)
	}

	targetVer := status.TargetVersion
	// Explicitly chose workspace private .go/ SDK (e.g. during stack init --go stack), just ensure downloaded.
	if hasCfg && cfg.Mode == GoModeStack {
		_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
		if err != nil {
			return GoStatusReport{}, err
		}
		if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeStack, Version: targetVer}); err != nil {
			return GoStatusReport{}, err
		}
		if err := SyncServiceLocalGoConfigs(root, sdkRoot); err != nil {
			return GoStatusReport{}, err
		}
		return CollectWorkspaceGoStatus(ctx, root)
	}

	// Interactive fresh clone or outdated local binding: let developer pick local SDK or stack .go/.
	if choose != nil {
		_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, choose, askProxy)
		if err != nil {
			return GoStatusReport{}, err
		}
		if err := SyncServiceLocalGoConfigs(root, sdkRoot); err != nil {
			return GoStatusReport{}, err
		}
		return CollectWorkspaceGoStatus(ctx, root)
	}

	// Non-interactive fresh clone / CI: reuse a compatible local SDK if present, else install private .go/.
	if installed := DiscoverLocalGo(ctx, root, targetVer); len(installed) > 0 {
		chosen := installed[0]
		if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{
			Mode:    GoModeLocal,
			Version: chosen.Version,
			GoRoot:  chosen.Root,
		}); err != nil {
			return GoStatusReport{}, err
		}
		if err := SyncServiceLocalGoConfigs(root, chosen.Root); err != nil {
			return GoStatusReport{}, err
		}
		return CollectWorkspaceGoStatus(ctx, root)
	}

	_, sdkRoot, err := stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
	if err != nil {
		return GoStatusReport{}, err
	}
	if err := SaveWorkspaceGoConfig(root, WorkspaceGoConfig{Mode: GoModeStack, Version: targetVer}); err != nil {
		return GoStatusReport{}, err
	}
	if err := SyncServiceLocalGoConfigs(root, sdkRoot); err != nil {
		return GoStatusReport{}, err
	}
	return CollectWorkspaceGoStatus(ctx, root)
}

func readLocalToolchainGoRoot(serviceDir string) string {
	b, err := os.ReadFile(filepath.Join(serviceDir, ".goairix.local.mk"))
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "GO_ROOT"); ok {
			rest = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rest), ":?="))
			rest = strings.ReplaceAll(rest, "$(CURDIR)", serviceDir)
			rest = filepath.Clean(rest)
			if rest != "." && rest != "" {
				return rest
			}
		}
	}
	return ""
}
