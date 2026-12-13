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
	"golang.org/x/mod/semver"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// RunWorkspaceUpgrade runs 3-way template upgrades across all or selected checked-out services in the workspace.
func RunWorkspaceUpgrade(ctx context.Context, root string, targets []string, dryRun bool, lang locale.Language, out io.Writer) error {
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
	selected, err := selectServices(m, plan.Services, targets)
	if err != nil {
		return err
	}

	var upgraded, upToDate, skipped int
	for _, s := range selected {
		if s.PendingClone {
			skipped++
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: skipped (not cloned)\n", "  - %s：已跳过（仓库未克隆）\n"), s.Alias)
			continue
		}
		if !dryRun {
			if err := scaffold.RecoverAdd(ctx, s.Path); err != nil {
				return fmt.Errorf("services.%s: %w", s.Alias, err)
			}
		}
		changes, err := scaffold.PlanUpgrade(ctx, s.Path)
		if err != nil {
			return fmt.Errorf("services.%s: %w", s.Alias, err)
		}
		paths := changes.Paths()
		if len(paths) == 0 {
			upToDate++
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: up to date\n", "  - %s：已是最新模板\n"), s.Alias)
			continue
		}
		if dryRun {
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: would update %d file(s)\n", "  - %s：预计更新 %d 个文件\n"), s.Alias, len(paths))
		} else {
			_, _ = fmt.Fprintf(out, lang.Text("  - %s: updating %d file(s)\n", "  - %s：正在更新 %d 个文件\n"), s.Alias, len(paths))
		}
		for _, p := range paths {
			_, _ = fmt.Fprintf(out, "      %s\n", p)
		}
		for _, note := range changes.Notes {
			_, _ = fmt.Fprintf(out, lang.Text("      note: %s\n", "      提示：%s\n"), note.In(lang))
		}
		if !dryRun {
			if err := scaffold.ApplyAdd(ctx, s.Path, changes); err != nil {
				return fmt.Errorf("services.%s: %w", s.Alias, err)
			}
		}
		upgraded++
	}

	if dryRun {
		_, _ = fmt.Fprintf(out, lang.Text("Dry-run summary: %d to upgrade, %d up to date, %d skipped.\n", "预览结果：%d 个待升级，%d 个已是最新，%d 个已跳过。\n"), upgraded, upToDate, skipped)
	} else {
		_, _ = fmt.Fprintf(out, lang.Text("Upgrade summary: %d upgraded, %d up to date, %d skipped.\n", "升级完成：%d 个已升级，%d 个已是最新，%d 个已跳过。\n"), upgraded, upToDate, skipped)
	}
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

	// Discover the highest semver version for each github.com/goairix/* module across ALL checked-out workspace services.
	highest := map[string]string{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		f, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		for _, req := range f.Require {
			if !strings.HasPrefix(req.Mod.Path, "github.com/goairix/") {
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
		changed := false
		for _, req := range f.Require {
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
				return updates, fmt.Errorf("services.%s: go mod tidy: %w\n%s", s.Alias, err, string(outBytes))
			}
		}
	}

	return updates, nil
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
