package stack

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// WorkspaceUpgradeOptions controls two-phase pre-flight checking, confirmation, and application
// for `goairix stack upgrade`.
type WorkspaceUpgradeOptions struct {
	Targets     []string
	DryRun      bool
	AutoConfirm bool
	// Confirm prompts the user after all targets pass pre-flight checks when DryRun and AutoConfirm
	// are both false. A nil Confirm indicates a non-interactive terminal, refusing writes unless
	// AutoConfirm (--yes) is set.
	Confirm func(readyNames []string) (bool, error)
}

type serviceUpgradeStatus int

const (
	serviceUpgradeReady serviceUpgradeStatus = iota
	serviceUpgradeUpToDate
	serviceUpgradeSkipped
	serviceUpgradeFailed
)

type serviceUpgradePlan struct {
	Service    ServicePlan
	Status     serviceUpgradeStatus
	SkipReason locale.Message
	Changes    scaffold.ChangeSet
	Err        error
}

// RunWorkspaceUpgrade performs a full read-only pre-flight check across all selected services and
// the enabled managed gateway before modifying any files. If any target fails pre-flight, zero
// files are written and a complete report (plus a selective-upgrade hint for passing targets) is
// shown. Otherwise, when DryRun is false, confirmation is required (interactively or via --yes)
// before applying changes.
func RunWorkspaceUpgrade(ctx context.Context, root string, opts WorkspaceUpgradeOptions, lang locale.Language, out io.Writer) error {
	return runWorkspaceUpgradeWithGatewayTarget(ctx, root, opts, lang, out, defaultGatewayUpgradeTarget)
}

func runWorkspaceUpgradeWithGatewayTarget(ctx context.Context, root string, opts WorkspaceUpgradeOptions, lang locale.Language, out io.Writer, gwTarget gatewayUpgradeTarget) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return err
	}
	selected, includeGateway, err := selectUpgradeTargets(m, plan, opts.Targets)
	if err != nil {
		return err
	}

	// Phase 1: Pre-flight check ALL selected targets without touching any working tree.
	servicePlans := make([]serviceUpgradePlan, 0, len(selected))
	for _, s := range selected {
		sp := serviceUpgradePlan{Service: s}
		switch {
		case s.PendingClone:
			sp.Status = serviceUpgradeSkipped
			sp.SkipReason = locale.Message{En: "not cloned", Zh: "仓库未克隆"}
		case s.Adopted:
			sp.Status = serviceUpgradeSkipped
			sp.SkipReason = locale.Message{En: "adopted service, no template lock", Zh: "存量纳管服务，无模板锁"}
		default:
			if !opts.DryRun {
				if rerr := scaffold.RecoverAdd(ctx, s.Path); rerr != nil {
					sp.Status = serviceUpgradeFailed
					sp.Err = rerr
					break
				}
			}
			changes, perr := scaffold.PlanUpgrade(ctx, s.Path)
			if perr != nil {
				sp.Status = serviceUpgradeFailed
				sp.Err = perr
			} else if len(changes.Paths()) == 0 {
				sp.Status = serviceUpgradeUpToDate
			} else {
				sp.Status = serviceUpgradeReady
				sp.Changes = changes
			}
		}
		servicePlans = append(servicePlans, sp)
	}

	var gwPlan gatewayUpgradePlan
	if includeGateway {
		gwPlan = planGatewayUpgrade(ctx, root, plan, gwTarget, lang)
	}

	// Phase 2: Render the complete pre-flight report before taking any write action.
	var readyNames, failedNames []string
	var upToDate, skipped int

	for _, sp := range servicePlans {
		switch sp.Status {
		case serviceUpgradeSkipped:
			skipped++
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: skipped (%s)\n", "  - %s：已跳过（%s）\n"), sp.Service.Alias, sp.SkipReason.In(lang))
		case serviceUpgradeUpToDate:
			upToDate++
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: up to date\n", "  - %s：已是最新模板\n"), sp.Service.Alias)
		case serviceUpgradeReady:
			readyNames = append(readyNames, sp.Service.Alias)
			paths := sp.Changes.Paths()
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: would update %d file(s)\n", "  - %s：预计更新 %d 个文件\n"), sp.Service.Alias, len(paths))
			for _, p := range paths {
				_, _ = fmt.Fprintf(out, "      %s\n", p)
			}
			for _, note := range sp.Changes.Notes {
				_, _ = fmt.Fprintf(out, lang.Text("      note: %s\n", "      提示：%s\n"), note.In(lang))
			}
		case serviceUpgradeFailed:
			failedNames = append(failedNames, sp.Service.Alias)
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: FAILED\n      %s\n", "  - %s：预检失败\n      %s\n"), sp.Service.Alias, lang.Localize(sp.Err))
		}
	}

	if includeGateway {
		switch {
		case gwPlan.Err != nil:
			failedNames = append(failedNames, "gateway")
			_, _ = fmt.Fprintf(out, lang.Text("  - gateway: FAILED\n      %s\n", "  - gateway：预检失败\n      %s\n"), lang.Localize(gwPlan.Err))
		case gwPlan.Status == gatewaySkipped:
			skipped++
			_, _ = fmt.Fprintf(out, lang.Text("  - gateway: skipped (%s)\n", "  - gateway：已跳过（%s）\n"), gwPlan.SkipReason.In(lang))
		case gwPlan.Status == gatewayUpToDate:
			upToDate++
			_, _ = fmt.Fprintf(out, lang.Text("  - gateway: up to date (%s)\n", "  - gateway：已是最新版本（%s）\n"), gwPlan.Target.Version)
		case gwPlan.Status == gatewayUpgraded:
			readyNames = append(readyNames, "gateway")
			shortTarget := shortSHA(gwPlan.Target.Commit)
			if gwPlan.Mode == gatewayModeFastForward {
				_, _ = fmt.Fprintf(out, lang.Text(
					"  - gateway: would fast-forward to %s (%s, %d file(s))\n",
					"  - gateway：预计快进升级至 %s（%s，涉及 %d 个文件）\n",
				), gwPlan.Target.Version, shortTarget, len(gwPlan.ChangedFiles))
			} else {
				_, _ = fmt.Fprintf(out, lang.Text(
					"  - gateway: would merge upstream %s (%s, clean 3-way merge)\n",
					"  - gateway：预计三方合并上游 %s（%s，预演无冲突）\n",
				), gwPlan.Target.Version, shortTarget)
			}
		}
	}

	// Abort before writing anything if any target failed pre-flight.
	if len(failedNames) > 0 {
		if len(readyNames) > 0 {
			_, _ = fmt.Fprintf(out, lang.Text(
				"Hint: %d target(s) passed pre-flight and can be upgraded individually: goairix stack upgrade %s\n",
				"提示：其余 %d 个目标预检通过，如需单独升级可执行：goairix stack upgrade %s\n",
			), len(readyNames), strings.Join(readyNames, " "))
		}
		return locale.Errorf(
			"pre-flight check failed for %d target(s) (%s); upgrade aborted (no files were modified)",
			"预检发现 %d 个目标存在阻塞问题（%s），已中止升级（未修改任何文件）",
			len(failedNames), strings.Join(failedNames, ", "),
		)
	}

	if opts.DryRun {
		_, _ = fmt.Fprintf(out, lang.Text("Dry-run summary: %d to upgrade, %d up to date, %d skipped.\n", "预览结果：%d 个待升级，%d 个已是最新，%d 个已跳过。\n"), len(readyNames), upToDate, skipped)
		return nil
	}

	if len(readyNames) == 0 {
		_, _ = fmt.Fprintf(out, lang.Text("Upgrade summary: 0 upgraded, %d up to date, %d skipped.\n", "升级完成：0 个已升级，%d 个已是最新，%d 个已跳过。\n"), upToDate, skipped)
		return nil
	}

	// Confirmation gate: require explicit user confirmation (interactive prompt or --yes) before writing.
	if !opts.AutoConfirm {
		if opts.Confirm == nil {
			return locale.Errorf(
				"pre-flight check passed (%d target(s) ready: %s), but stdin is not interactive; re-run with --yes (-y) to apply",
				"预检通过（%d 个目标可升级：%s），但当前非交互终端，未执行写入；请附加 --yes（或 -y）确认升级",
				len(readyNames), strings.Join(readyNames, ", "),
			)
		}
		ok, cerr := opts.Confirm(readyNames)
		if cerr != nil {
			return cerr
		}
		if !ok {
			_, _ = fmt.Fprintln(out, lang.Text(
				"Upgrade cancelled; no files were modified.",
				"已取消升级，未修改任何文件。",
			))
			return nil
		}
	}

	// Phase 3: Apply all pre-flight verified targets.
	var upgraded int
	for _, sp := range servicePlans {
		if sp.Status != serviceUpgradeReady {
			continue
		}
		_, _ = fmt.Fprintf(out, lang.Text("  - %s: applying %d file(s)…\n", "  - %s：正在应用 %d 个文件变更…\n"), sp.Service.Alias, len(sp.Changes.Paths()))
		if err := scaffold.ApplyAdd(ctx, sp.Service.Path, sp.Changes); err != nil {
			return fmt.Errorf("services.%s: %w", sp.Service.Alias, err)
		}
		upgraded++
	}

	if includeGateway && gwPlan.Status == gatewayUpgraded {
		if err := applyGatewayUpgrade(ctx, root, m, plan, gwPlan, lang, out); err != nil {
			return locale.Errorf("gateway: %w", "gateway：%w", err)
		}
		upgraded++
	}

	_, _ = fmt.Fprintf(out, lang.Text("Upgrade summary: %d upgraded, %d up to date, %d skipped.\n", "升级完成：%d 个已升级，%d 个已是最新，%d 个已跳过。\n"), upgraded, upToDate, skipped)
	return nil
}

// DepsSyncOptions controls workspace goairix/* dependency alignment.
type DepsSyncOptions struct {
	Targets []string
	DryRun  bool
	NoTidy  bool
}

// DepUpdate describes one go.mod version update planned or applied by stack deps sync.
type DepUpdate struct {
	Alias   string
	Module  string
	FromVer string
	ToVer   string
}

// RunWorkspaceDepsSync aligns github.com/goairix/* dependency versions across workspace services to the highest
// semver version used in the workspace, then optionally runs `go mod tidy` on modified services.
func RunWorkspaceDepsSync(ctx context.Context, root string, opts DepsSyncOptions, lang locale.Language, out io.Writer) ([]DepUpdate, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return nil, err
	}
	m, err := Load(root)
	if err != nil {
		return nil, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return nil, err
	}
	selected, err := selectServices(m, plan.Services, opts.Targets)
	if err != nil {
		return nil, err
	}

	// Discover the highest semver version for each github.com/goairix/* module across ALL checked-out workspace services,
	// excluding each service's own intra-repo api submodule (which stays pinned at v0.0.0 via replace => ./api).
	highest := map[string]string{}
	peerAPIModules := map[string]bool{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(s.Path, "api", "go.mod")); err == nil {
			if apiMF, err := modfile.Parse(filepath.Join(s.Path, "api", "go.mod"), raw, nil); err == nil && apiMF.Module != nil {
				peerAPIModules[apiMF.Module.Mod.Path] = true
			}
		}
		f, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		ownAPI := ownAPIModule(f)
		for _, req := range f.Require {
			if !strings.HasPrefix(req.Mod.Path, "github.com/goairix/") || req.Mod.Path == ownAPI {
				continue
			}
			cur := highest[req.Mod.Path]
			if cur == "" || compareModVersion(req.Mod.Version, cur) > 0 {
				highest[req.Mod.Path] = req.Mod.Version
			}
		}
	}

	var updates []DepUpdate
	var touched []ServicePlan
	for _, s := range selected {
		if s.PendingClone {
			continue
		}
		goModPath := filepath.Join(s.Path, "go.mod")
		f, err := parseServiceGoMod(s.Path)
		if err != nil {
			return nil, fmt.Errorf("services.%s: %w", s.Alias, err)
		}
		ownAPI := ownAPIModule(f)
		changed := false
		for _, req := range f.Require {
			if req.Mod.Path == ownAPI {
				continue
			}
			targetVer, ok := highest[req.Mod.Path]
			if !ok || req.Mod.Version == targetVer {
				continue
			}
			updates = append(updates, DepUpdate{
				Alias:   s.Alias,
				Module:  req.Mod.Path,
				FromVer: req.Mod.Version,
				ToVer:   targetVer,
			})
			if !opts.DryRun {
				if err := f.AddRequire(req.Mod.Path, targetVer); err != nil {
					return nil, fmt.Errorf("services.%s: %w", s.Alias, err)
				}
			}
			changed = true
		}
		if changed {
			if !opts.DryRun {
				formatted, err := f.Format()
				if err != nil {
					return nil, fmt.Errorf("services.%s: format go.mod: %w", s.Alias, err)
				}
				if err := os.WriteFile(goModPath, formatted, 0644); err != nil {
					return nil, fmt.Errorf("services.%s: write go.mod: %w", s.Alias, err)
				}
			}
			touched = append(touched, s)
		}
	}

	if len(updates) == 0 {
		_, _ = fmt.Fprintln(out, lang.Text("All workspace goairix/* dependencies are aligned.", "工作区各服务的 goairix/* 依赖版本已一致。"))
		return nil, nil
	}

	for _, u := range updates {
		prefix := "  - "
		if opts.DryRun {
			prefix = "  [dry-run] "
		}
		_, _ = fmt.Fprintf(out, "%s%-14s %s: %s -> %s\n", prefix, u.Alias, u.Module, u.FromVer, u.ToVer)
	}

	if !opts.DryRun && !opts.NoTidy {
		for _, s := range touched {
			f, err := parseServiceGoMod(s.Path)
			if err == nil {
				if placeholder := findExternalAPIPlaceholder(f); placeholder != "" {
					_, _ = fmt.Fprintf(out, lang.Text(
						"Note: skipped `go mod tidy` in %s (contains unreleased contract placeholder %s resolved via workspace go.work).\n",
						"提示：已跳过 %s 的 `go mod tidy`（包含通过工作区 go.work 解析的未发布契约占位依赖 %s）。\n",
					), s.Alias, placeholder)
					continue
				}
			}
			goRoot, err := ResolveServiceGo(ctx, s.Path)
			if err != nil {
				return updates, fmt.Errorf("services.%s: %w", s.Alias, err)
			}
			goBin := filepath.Join(goRoot, "bin", "go")
			if _, err := os.Stat(goBin + ".exe"); err == nil {
				goBin += ".exe"
			}
			cmd := exec.CommandContext(ctx, goBin, "mod", "tidy")
			cmd.Dir = s.Path
			env := map[string]string{"GOWORK": "off", "GOTOOLCHAIN": "local"}
			if m.GoProxy != "" {
				env["GOPROXY"] = m.GoProxy
			}
			cmd.Env = mergeProcessEnv(os.Environ(), env)
			_, _ = fmt.Fprintf(out, lang.Text("Running `go mod tidy` in %s…\n", "正在 %s 中执行 `go mod tidy`…\n"), s.Alias)
			if outBytes, err := cmd.CombinedOutput(); err != nil {
				if f != nil && hasWorkspacePeerAPIDep(f, peerAPIModules) && ResolveStackGoWork(root) != "off" {
					_, _ = fmt.Fprintf(out, lang.Text(
						"Note: skipped `go mod tidy` in %s (workspace peer contract tag may not be pushed to remote yet; local builds use go.work).\n",
						"提示：已跳过 %s 的 `go mod tidy`（工作区对端契约标签可能尚未推送到远端；本地编译由 go.work 解析）。\n",
					), s.Alias)
					continue
				}
				return updates, fmt.Errorf("services.%s: go mod tidy: %w\n%s", s.Alias, err, string(outBytes))
			}
		}
	}

	return updates, nil
}

func ownAPIModule(f *modfile.File) string {
	if f == nil || f.Module == nil {
		return ""
	}
	root, _, _ := module.SplitPathVersion(strings.TrimSuffix(f.Module.Mod.Path, "/"))
	if root == "" {
		root = strings.TrimSuffix(f.Module.Mod.Path, "/")
	}
	return root + "/api"
}

func findExternalAPIPlaceholder(f *modfile.File) string {
	ownAPI := ownAPIModule(f)
	for _, req := range f.Require {
		if req.Mod.Version == "v0.0.0" && strings.HasSuffix(req.Mod.Path, "/api") && req.Mod.Path != ownAPI {
			return req.Mod.Path + "@" + req.Mod.Version
		}
	}
	return ""
}

func hasWorkspacePeerAPIDep(f *modfile.File, peerAPIModules map[string]bool) bool {
	ownAPI := ownAPIModule(f)
	for _, req := range f.Require {
		if req.Mod.Path != ownAPI && peerAPIModules[req.Mod.Path] {
			return true
		}
	}
	return false
}

func selectUpgradeTargets(m Manifest, plan WorkspacePlan, targets []string) ([]ServicePlan, bool, error) {
	if len(targets) == 0 {
		return plan.Services, plan.Gateway != nil, nil
	}
	var serviceTargets []string
	includeGateway := false
	for _, t := range targets {
		if t == "gateway" {
			if plan.Gateway == nil {
				return nil, false, locale.Errorf(
					"gateway is not enabled in %s",
					"%s 中未启用托管网关",
					ManifestFile,
				)
			}
			includeGateway = true
			continue
		}
		serviceTargets = append(serviceTargets, t)
	}
	if len(serviceTargets) == 0 {
		return nil, includeGateway, nil
	}
	selected, err := selectServices(m, plan.Services, serviceTargets)
	if err != nil {
		return nil, false, err
	}
	return selected, includeGateway, nil
}

func selectServices(m Manifest, all []ServicePlan, targets []string) ([]ServicePlan, error) {
	if len(targets) == 0 {
		return all, nil
	}
	for _, t := range targets {
		if _, ok := m.Services[t]; !ok {
			return nil, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", t)
		}
	}
	var out []ServicePlan
	for _, s := range all {
		if slices.Contains(targets, s.Alias) {
			out = append(out, s)
		}
	}
	return out, nil
}

func parseServiceGoMod(serviceDir string) (*modfile.File, error) {
	p := filepath.Join(serviceDir, "go.mod")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return modfile.Parse(p, b, nil)
}

func compareModVersion(a, b string) int {
	if semver.IsValid(a) && semver.IsValid(b) {
		return semver.Compare(a, b)
	}
	return strings.Compare(a, b)
}
