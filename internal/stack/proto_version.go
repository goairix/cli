package stack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/goairix/cli/internal/locale"
)

// ProtoStatusReport summarizes the api/ sub-module contract versioning state of one grpc-server service.
type ProtoStatusReport struct {
	Alias             string `json:"alias,omitempty"`
	ServiceDir        string `json:"service_dir"`
	APIModule         string `json:"api_module"`
	LatestTag         string `json:"latest_tag,omitempty"`
	LatestVersion     string `json:"latest_version,omitempty"`
	UnreleasedCommits int    `json:"unreleased_commits"`
	Dirty             bool   `json:"dirty"`
}

// ProtoConsumerEdge describes one caller service's dependency on a workspace peer's api/ contract module.
type ProtoConsumerEdge struct {
	Caller           string `json:"caller"`
	Peer             string `json:"peer"`
	Module           string `json:"module"`
	CurrentVersion   string `json:"current_version"`
	LatestVersion    string `json:"latest_version,omitempty"`
	HasLegacyReplace bool   `json:"has_legacy_replace,omitempty"`
	Status           string `json:"status"` // up-to-date | outdated | dev-placeholder | unreleased-peer | legacy-replace
}

// WorkspaceProtoReport aggregates contract status across all workspace providers and callers.
type WorkspaceProtoReport struct {
	Workspace string              `json:"workspace"`
	GoWork    string              `json:"go_work,omitempty"`
	Providers []ProtoStatusReport `json:"providers"`
	Consumers []ProtoConsumerEdge `json:"consumers"`
}

// ProtoReleaseOptions configures `goairix proto release`.
type ProtoReleaseOptions struct {
	DryRun       bool
	SkipBreaking bool
}

// LatestProtoAPIVersion returns the highest SemVer `api/vX.Y.Z` Git tag in serviceDir.
// Returns ("", "", nil) when no api/v* tags exist yet.
func LatestProtoAPIVersion(serviceDir string) (string, string, error) {
	out, err := exec.Command("git", "-C", serviceDir, "tag", "-l", "api/v*").Output()
	if err != nil {
		return "", "", nil
	}
	var bestTag, bestVer string
	for line := range strings.SplitSeq(string(out), "\n") {
		tag := strings.TrimSpace(line)
		if !strings.HasPrefix(tag, "api/v") {
			continue
		}
		ver := strings.TrimPrefix(tag, "api/")
		if !semver.IsValid(ver) {
			continue
		}
		if bestVer == "" || semver.Compare(ver, bestVer) > 0 {
			bestTag = tag
			bestVer = ver
		}
	}
	return bestTag, bestVer, nil
}

// InspectProtoStatus inspects the api/ sub-module contract status of a single service directory.
func InspectProtoStatus(ctx context.Context, serviceDir string) (ProtoStatusReport, error) {
	abs, err := filepath.Abs(serviceDir)
	if err != nil {
		return ProtoStatusReport{}, err
	}
	apiModPath := filepath.Join(abs, "api", "go.mod")
	raw, err := os.ReadFile(apiModPath)
	if err != nil {
		return ProtoStatusReport{}, locale.Errorf(
			"no api/go.mod found in %s (enable grpc-server first)",
			"%s 中未找到 api/go.mod（请先启用 grpc-server 组件）",
			abs,
		)
	}
	mf, err := modfile.Parse(apiModPath, raw, nil)
	if err != nil || mf.Module == nil {
		return ProtoStatusReport{}, fmt.Errorf("parse %s: %w", apiModPath, err)
	}
	rep := ProtoStatusReport{
		ServiceDir: abs,
		APIModule:  mf.Module.Mod.Path,
	}
	rep.LatestTag, rep.LatestVersion, _ = LatestProtoAPIVersion(abs)

	if stOut, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", abs, "status", "--porcelain", "--", "api").Output(); err == nil {
		rep.Dirty = strings.TrimSpace(string(stOut)) != ""
	}
	revRange := "HEAD"
	if rep.LatestTag != "" {
		revRange = rep.LatestTag + "..HEAD"
	}
	if cntOut, err := exec.CommandContext(ctx, "git", "-C", abs, "rev-list", "--count", revRange, "--", "api").Output(); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(cntOut))); err == nil {
			rep.UnreleasedCommits = n
		}
	}
	return rep, nil
}

// WriteProtoStatus prints a single service's proto contract status.
func WriteProtoStatus(rep ProtoStatusReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	ver := rep.LatestTag
	if ver == "" {
		ver = lang.Text("(unreleased)", "（尚未发布）")
	}
	_, _ = fmt.Fprintf(out, lang.Text("API Module:  %s\n", "契约模块：  %s\n"), rep.APIModule)
	_, _ = fmt.Fprintf(out, lang.Text("Latest Tag:  %s\n", "最新标签：  %s\n"), ver)
	_, _ = fmt.Fprintf(out, lang.Text("Unreleased:  %d commit(s) touching api/\n", "未发布提交：%d 个涉及 api/ 的提交\n"), rep.UnreleasedCommits)
	if rep.Dirty {
		_, _ = fmt.Fprintln(out, lang.Text("Working Dir: dirty (uncommitted changes under api/)", "工作区状态：有未提交的 api/ 改动"))
	} else {
		_, _ = fmt.Fprintln(out, lang.Text("Working Dir: clean", "工作区状态：干净"))
	}
	return nil
}

// ReleaseProtoContract validates api/ cleanliness, runs buf lint/breaking checks, and creates an annotated api/vX.Y.Z tag.
func ReleaseProtoContract(ctx context.Context, serviceDir, bumpOrVersion string, opts ProtoReleaseOptions, lang locale.Language, out io.Writer) error {
	rep, err := InspectProtoStatus(ctx, serviceDir)
	if err != nil {
		return err
	}
	if rep.Dirty {
		return locale.Errorf(
			"api/ has uncommitted changes; commit generated proto files before releasing a contract tag",
			"api/ 目录下有未提交的改动，请先生成并提交 proto 与 .pb.go 变更后再发布契约标签",
		)
	}
	// Verify repo has at least one commit (HEAD exists).
	if err := exec.CommandContext(ctx, "git", "-C", rep.ServiceDir, "rev-parse", "--verify", "HEAD").Run(); err != nil {
		return locale.Errorf(
			"repository has no commits yet; create an initial commit before releasing a proto contract",
			"当前仓库尚无任何提交，请先完成首次提交后再发布 proto 契约",
		)
	}

	nextVer, isMajor, err := resolveNextProtoVersion(rep.LatestVersion, bumpOrVersion)
	if err != nil {
		return err
	}
	nextTag := "api/" + nextVer

	// Check tag does not already exist.
	if err := exec.CommandContext(ctx, "git", "-C", rep.ServiceDir, "rev-parse", "-q", "--verify", "refs/tags/"+nextTag).Run(); err == nil {
		return locale.Errorf("tag %s already exists", "标签 %s 已存在", nextTag)
	}

	// Run buf lint & breaking check when api/buf.yaml exists.
	apiDir := filepath.Join(rep.ServiceDir, "api")
	if _, err := os.Stat(filepath.Join(apiDir, "buf.yaml")); err == nil {
		bufBin := findBufBinary()
		if bufBin == "" {
			_, _ = fmt.Fprintln(out, lang.Text(
				"Warning: `buf` not found in PATH — skipped buf lint/breaking checks (install buf to enforce proto compatibility).",
				"警告：PATH 中未找到 `buf`，已跳过 buf lint / breaking 兼容检查（建议安装 buf 以防破坏性变更）。",
			))
		} else {
			cmd := exec.CommandContext(ctx, bufBin, "lint")
			cmd.Dir = apiDir
			if lintOut, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("buf lint failed:\n%s", strings.TrimSpace(string(lintOut)))
			}
			if rep.LatestTag != "" && !opts.SkipBreaking {
				if err := runBufBreakingAgainstTag(ctx, bufBin, rep.ServiceDir, apiDir, rep.LatestTag); err != nil {
					if !isMajor {
						return locale.Errorf(
							"breaking proto changes detected against %s (bump major version or pass --skip-breaking):\n%s",
							"对比 %s 检测到破坏性 Proto 变更（请升级 major 版本或显式传 --skip-breaking）：\n%s",
							rep.LatestTag, err.Error(),
						)
					}
				}
			}
		}
	}

	if opts.DryRun {
		_, _ = fmt.Fprintf(out, lang.Text(
			"[dry-run] Would tag %s (%s -> %s)\n",
			"[演练] 将创建契约标签 %s（%s -> %s）\n",
		), nextTag, nonEmptyOr(rep.LatestTag, "none"), nextTag)
		return nil
	}

	tagCmd := exec.CommandContext(ctx, "git", "-C", rep.ServiceDir, "tag", "-a", nextTag, "-m", "Release "+nextTag)
	if tagOut, err := tagCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git tag %s: %w\n%s", nextTag, err, strings.TrimSpace(string(tagOut)))
	}
	if lang == locale.Chinese {
		_, _ = fmt.Fprintf(out, "已为 %s 创建 Proto 契约标签 %s。\n", rep.APIModule, nextTag)
	} else {
		_, _ = fmt.Fprintf(out, "Created proto contract tag %s for %s.\n", nextTag, rep.APIModule)
	}
	_, _ = fmt.Fprintf(out, lang.Text(
		"Next steps:\n  1. Push the tag: git push origin %s\n  2. Update callers in workspace: goairix stack proto sync\n",
		"后续步骤：\n  1. 推送契约标签：git push origin %s\n  2. 在工作区同步调用方版本：goairix stack proto sync\n",
	), nextTag)
	return nil
}

func resolveNextProtoVersion(latest, arg string) (string, bool, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		if latest == "" {
			return "v0.1.0", false, nil
		}
		arg = "patch"
	}
	switch arg {
	case "patch", "minor", "major":
		if latest == "" {
			if arg == "major" {
				return "v1.0.0", true, nil
			}
			return "v0.1.0", false, nil
		}
		maj, min, pat, err := parseSemVerCore(latest)
		if err != nil {
			return "", false, err
		}
		switch arg {
		case "major":
			return fmt.Sprintf("v%d.0.0", maj+1), true, nil
		case "minor":
			return fmt.Sprintf("v%d.%d.0", maj, min+1), false, nil
		default:
			return fmt.Sprintf("v%d.%d.%d", maj, min, pat+1), false, nil
		}
	default:
		v := strings.TrimPrefix(arg, "api/")
		if !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		if !semver.IsValid(v) {
			return "", false, locale.Errorf("invalid version %q (use patch, minor, major, or vX.Y.Z)", "无效版本号 %q（请使用 patch、minor、major 或 vX.Y.Z）", arg)
		}
		if latest != "" && semver.Compare(v, latest) <= 0 {
			return "", false, locale.Errorf("version %s must be greater than latest %s", "新版本 %s 必须高于当前最新版本 %s", v, latest)
		}
		isMajor := false
		if latest != "" {
			curMaj, _, _, err1 := parseSemVerCore(latest)
			newMaj, _, _, err2 := parseSemVerCore(v)
			if err1 == nil && err2 == nil && newMaj > curMaj {
				isMajor = true
			}
		}
		return v, isMajor, nil
	}
}

func parseSemVerCore(v string) (int, int, int, error) {
	core := strings.TrimPrefix(semver.Canonical(v), "v")
	core, _, _ = strings.Cut(core, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid semver %q", v)
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, fmt.Errorf("invalid semver %q", v)
	}
	return maj, min, pat, nil
}

// runBufBreakingAgainstTag mirrors the service Makefile's proto-breaking check:
// archives refs/tags/<tag>:api into a temporary tar file and runs `buf breaking` inside api/.
func runBufBreakingAgainstTag(ctx context.Context, bufBin, serviceDir, apiDir, tag string) error {
	tmpFile, err := os.CreateTemp("", "goairix-proto-baseline-*.tar")
	if err != nil {
		return err
	}
	tarPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() { _ = os.Remove(tarPath) }()

	archCmd := exec.CommandContext(ctx, "git", "-C", serviceDir, "archive", "--format=tar", "-o", tarPath, "refs/tags/"+tag+":api")
	if archOut, err := archCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git archive %s:api: %w\n%s", tag, err, strings.TrimSpace(string(archOut)))
	}
	bCmd := exec.CommandContext(ctx, bufBin, "breaking", "--against", tarPath+"#format=tar")
	bCmd.Dir = apiDir
	if breakOut, err := bCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(breakOut)))
	}
	return nil
}

func findBufBinary() string {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	if p, err := exec.LookPath("buf" + exe); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		cand := filepath.Join(home, "go", "bin", "buf"+exe)
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return findCachedGoairixTool("", "buf")
}

func nonEmptyOr(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

// InspectWorkspaceProto collects proto contract status across all providers and consumers in a workspace.
func InspectWorkspaceProto(ctx context.Context, root string) (WorkspaceProtoReport, error) {
	real, err := checkStackDirectory(root)
	if err != nil {
		return WorkspaceProtoReport{}, err
	}
	m, err := Load(real)
	if err != nil {
		return WorkspaceProtoReport{}, err
	}
	plan, err := PreviewPlan(real, m)
	if err != nil {
		return WorkspaceProtoReport{}, err
	}

	rep := WorkspaceProtoReport{
		Workspace: m.Name,
	}
	if gw := ResolveStackGoWork(real); gw != "off" {
		rep.GoWork = gw
	}

	providerByMod := map[string]ProtoStatusReport{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.Path, "api", "go.mod")); err != nil {
			continue
		}
		ps, err := InspectProtoStatus(ctx, s.Path)
		if err != nil {
			continue
		}
		ps.Alias = s.Alias
		rep.Providers = append(rep.Providers, ps)
		providerByMod[ps.APIModule] = ps
	}

	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		mf, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		ownMod := ""
		if mf.Module != nil {
			ownMod = mf.Module.Mod.Path
		}
		legacyReplaces := map[string]bool{}
		for _, r := range mf.Replace {
			if r.New.Version == "" && isEscapingLocalPath(r.New.Path) {
				legacyReplaces[r.Old.Path] = true
			}
		}
		seenMod := map[string]bool{}
		for _, req := range mf.Require {
			prov, ok := providerByMod[req.Mod.Path]
			if !ok || req.Mod.Path == ownMod+"/api" {
				continue
			}
			seenMod[req.Mod.Path] = true
			hasRep := legacyReplaces[req.Mod.Path]
			status := classifyProtoConsumer(req.Mod.Version, prov.LatestVersion, hasRep)
			rep.Consumers = append(rep.Consumers, ProtoConsumerEdge{
				Caller:           s.Alias,
				Peer:             prov.Alias,
				Module:           req.Mod.Path,
				CurrentVersion:   req.Mod.Version,
				LatestVersion:    prov.LatestVersion,
				HasLegacyReplace: hasRep,
				Status:           status,
			})
		}
		// Also surface legacy local replace entries that might lack an explicit require line.
		for mod := range legacyReplaces {
			if seenMod[mod] {
				continue
			}
			prov, ok := providerByMod[mod]
			if !ok {
				continue
			}
			rep.Consumers = append(rep.Consumers, ProtoConsumerEdge{
				Caller:           s.Alias,
				Peer:             prov.Alias,
				Module:           mod,
				CurrentVersion:   "(replace-only)",
				LatestVersion:    prov.LatestVersion,
				HasLegacyReplace: true,
				Status:           "legacy-replace",
			})
		}
	}

	return rep, nil
}

func classifyProtoConsumer(cur, latest string, hasLegacyReplace bool) string {
	if hasLegacyReplace {
		return "legacy-replace"
	}
	if latest == "" {
		if cur == "v0.0.0" {
			return "dev-placeholder"
		}
		return "unreleased-peer"
	}
	if cur == "v0.0.0" {
		return "dev-placeholder"
	}
	if cur == latest {
		return "up-to-date"
	}
	return "outdated"
}

// isEscapingLocalPath reports whether a go.mod replace target escapes the service repository
// (e.g., ../passport/api or an absolute filesystem path). Intra-repo paths like ./api return false.
func isEscapingLocalPath(p string) bool {
	if p == "" {
		return false
	}
	if filepath.IsAbs(p) {
		return true
	}
	cleaned := filepath.Clean(filepath.FromSlash(p))
	return cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator))
}

// WriteWorkspaceProtoStatus prints the workspace-wide proto contract version overview.
func WriteWorkspaceProtoStatus(rep WorkspaceProtoReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	_, _ = fmt.Fprintf(out, lang.Text("Workspace Proto Contracts: %s\n", "工作区 Proto 契约状态：%s\n"), rep.Workspace)
	if rep.GoWork != "" {
		_, _ = fmt.Fprintf(out, lang.Text("Local Multi-Module Resolution: %s\n", "本地多模块解析：%s\n"), rep.GoWork)
	} else {
		_, _ = fmt.Fprintln(out, lang.Text("Local Multi-Module Resolution: go.work not generated yet (run `goairix stack sync`)", "本地多模块解析：尚未生成 go.work（可执行 `goairix stack sync`）"))
	}

	_, _ = fmt.Fprintln(out, lang.Text("\nContract Providers (api/ modules):", "\n契约提供方（api/ 子模块）："))
	if len(rep.Providers) == 0 {
		_, _ = fmt.Fprintln(out, lang.Text("  (none)", "  （无）"))
	} else {
		for _, p := range rep.Providers {
			tag := nonEmptyOr(p.LatestTag, lang.Text("(unreleased)", "（未发布）"))
			extra := ""
			if p.Dirty {
				extra += lang.Text(" [dirty]", " [有未提交改动]")
			}
			if p.UnreleasedCommits > 0 {
				extra += fmt.Sprintf(lang.Text(" [+%d commits]", " [+%d 未发布提交]"), p.UnreleasedCommits)
			}
			_, _ = fmt.Fprintf(out, "  %-14s %-16s %s%s\n", p.Alias, tag, p.APIModule, extra)
		}
	}

	_, _ = fmt.Fprintln(out, lang.Text("\nContract Consumers (caller go.mod requires):", "\n契约调用方（调用方 go.mod 依赖）："))
	if len(rep.Consumers) == 0 {
		_, _ = fmt.Fprintln(out, lang.Text("  (none)", "  （无）"))
	} else {
		for _, c := range rep.Consumers {
			latest := nonEmptyOr(c.LatestVersion, "-")
			_, _ = fmt.Fprintf(out, "  %-12s -> %-12s current=%-12s latest=%-10s [%s]\n",
				c.Caller, c.Peer, c.CurrentVersion, latest, c.Status)
		}
	}
	return nil
}

// SyncWorkspaceProto aligns caller services' go.mod require versions with each peer's latest
// `api/v*` tag, strips any legacy cross-repo local `replace` directives, and refreshes go.work.
func SyncWorkspaceProto(ctx context.Context, root string, peers []string, dryRun bool, lang locale.Language, out io.Writer) error {
	real, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(real)
	if err != nil {
		return err
	}
	plan, err := PreviewPlan(real, m)
	if err != nil {
		return err
	}
	rep, err := InspectWorkspaceProto(ctx, real)
	if err != nil {
		return err
	}

	peerFilter := func(alias string) bool {
		return len(peers) == 0 || slices.Contains(peers, alias)
	}
	serviceByAlias := map[string]ServicePlan{}
	for _, s := range plan.Services {
		serviceByAlias[s.Alias] = s
	}

	providerByMod := map[string]ProtoStatusReport{}
	for _, p := range rep.Providers {
		if peerFilter(p.Alias) {
			providerByMod[p.APIModule] = p
		}
	}

	changes := 0
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		modPath := filepath.Join(s.Path, "go.mod")
		mf, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		ownMod := ""
		if mf.Module != nil {
			ownMod = mf.Module.Mod.Path
		}
		modified := false

		// 1. Clean up any legacy cross-repo relative replace pointing to a workspace peer api module.
		for _, r := range slices.Clone(mf.Replace) {
			if r.New.Version != "" || !isEscapingLocalPath(r.New.Path) {
				continue
			}
			prov, ok := providerByMod[r.Old.Path]
			if !ok {
				continue
			}
			_, _ = fmt.Fprintf(out, lang.Text(
				"%s: remove legacy local replace %s => %s (handled by workspace go.work)\n",
				"%s：移除遗留本地 replace %s => %s（改由工作区 go.work 接管）\n",
			), s.Alias, r.Old.Path, r.New.Path)
			if !dryRun {
				_ = mf.DropReplace(r.Old.Path, r.Old.Version)
				if prov.LatestVersion != "" {
					_ = mf.AddRequire(prov.APIModule, prov.LatestVersion)
				}
			}
			modified = true
			changes++
		}

		// 2. Align require versions to each peer's latest released api/v* tag.
		for _, req := range slices.Clone(mf.Require) {
			prov, ok := providerByMod[req.Mod.Path]
			if !ok || req.Mod.Path == ownMod+"/api" {
				continue
			}
			if prov.LatestVersion == "" {
				_, _ = fmt.Fprintf(out, lang.Text(
					"%s: %s is still %s (peer %s has no api/v* tag yet — run `goairix proto release` in %s)\n",
					"%s：%s 仍为 %s（目标服务 %s 尚未打 api/v* 标签，请先在 %s 中执行 `goairix proto release`）\n",
				), s.Alias, prov.APIModule, req.Mod.Version, prov.Alias, prov.Alias)
				continue
			}
			if req.Mod.Version == prov.LatestVersion {
				continue
			}
			_, _ = fmt.Fprintf(out, lang.Text(
				"%s: update %s %s -> %s\n",
				"%s：更新 %s %s -> %s\n",
			), s.Alias, prov.APIModule, req.Mod.Version, prov.LatestVersion)
			if !dryRun {
				_ = mf.AddRequire(prov.APIModule, prov.LatestVersion)
			}
			modified = true
			changes++
		}

		if modified && !dryRun {
			formatted, err := mf.Format()
			if err != nil {
				return fmt.Errorf("format %s: %w", modPath, err)
			}
			if err := os.WriteFile(modPath, formatted, 0644); err != nil {
				return err
			}
		}
	}

	if !dryRun {
		if _, _, err := SyncWorkspaceGoWork(real); err != nil {
			return err
		}
		_ = SyncWorkspaceAgentDocs(real)
	}
	if changes == 0 {
		_, _ = fmt.Fprintln(out, lang.Text("All workspace proto contract references are already clean and up to date.", "工作区内所有 Proto 契约依赖均已整洁且处于最新状态。"))
	} else if dryRun {
		_, _ = fmt.Fprintf(out, lang.Text("[dry-run] %d change(s) planned.\n", "[演练] 计划执行 %d 项更新。\n"), changes)
	}
	return nil
}
