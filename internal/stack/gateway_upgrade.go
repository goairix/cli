package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

type gatewayUpgradeTarget struct {
	Version string
	Commit  string
	Repo    string
}

var defaultGatewayUpgradeTarget = gatewayUpgradeTarget{
	Version: gatewayVersion,
	Commit:  gatewayCommit,
	Repo:    gatewayRepo,
}

type gatewayUpgradeStatus int

const (
	gatewayUpgraded gatewayUpgradeStatus = iota
	gatewayUpToDate
	gatewaySkipped
)

// upgradeGateway safely upgrades a workspace's managed gateway repository to the pinned
// upstream release commit. Fast-forward upgrades and conflict-free 3-way merges (for forks)
// are verified with `go build ./...` and automatically rolled back on build failure.
// Conflicting merges are detected in memory without modifying the working tree.
func upgradeGateway(
	ctx context.Context,
	root string,
	m Manifest,
	plan WorkspacePlan,
	target gatewayUpgradeTarget,
	dryRun bool,
	lang locale.Language,
	out io.Writer,
) (gatewayUpgradeStatus, error) {
	gw := plan.Gateway
	if gw == nil {
		return gatewaySkipped, nil
	}
	if gw.PendingClone {
		_, _ = fmt.Fprintln(out, lang.Text(
			"  - gateway: skipped (not cloned; run `goairix stack sync` to fetch)",
			"  - gateway：已跳过（仓库未克隆，可运行 `goairix stack sync` 拉取）",
		))
		return gatewaySkipped, nil
	}
	topLevel, err := runGitOutput(ctx, gw.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		_, _ = fmt.Fprintln(out, lang.Text(
			"  - gateway: skipped (not a git repository)",
			"  - gateway：已跳过（非 Git 仓库）",
		))
		return gatewaySkipped, nil
	}
	canonTop, errTop := canonicalPath(topLevel)
	canonGW, errGW := canonicalPath(gw.Path)
	if errTop != nil || errGW != nil || canonTop != canonGW {
		_, _ = fmt.Fprintln(out, lang.Text(
			"  - gateway: skipped (not a standalone git repository)",
			"  - gateway：已跳过（非独立 Git 仓库）",
		))
		return gatewaySkipped, nil
	}

	oldHEAD, err := runGitOutput(ctx, gw.Path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return gatewaySkipped, locale.Errorf("resolve HEAD: %w", "解析 HEAD 失败：%w", err)
	}
	shortTarget := target.Commit
	if len(shortTarget) > 7 {
		shortTarget = shortTarget[:7]
	}

	// Fast path: if target commit is already present and an ancestor of HEAD, avoid network I/O.
	if gitHasCommit(ctx, gw.Path, target.Commit) && gitIsAncestor(ctx, gw.Path, target.Commit, oldHEAD) {
		_, _ = fmt.Fprintf(out, lang.Text(
			"  - gateway: up to date (%s)\n",
			"  - gateway：已是最新版本（%s）\n",
		), target.Version)
		return gatewayUpToDate, nil
	}

	if !gitHasCommit(ctx, gw.Path, target.Commit) {
		if err := gitFetchGatewayCommit(ctx, gw.Path, target); err != nil {
			return gatewaySkipped, err
		}
	}

	if gitIsAncestor(ctx, gw.Path, target.Commit, oldHEAD) {
		_, _ = fmt.Fprintf(out, lang.Text(
			"  - gateway: up to date (%s)\n",
			"  - gateway：已是最新版本（%s）\n",
		), target.Version)
		return gatewayUpToDate, nil
	}

	if _, err := runGitOutput(ctx, gw.Path, "symbolic-ref", "--quiet", "HEAD"); err != nil {
		return gatewaySkipped, locale.Errorf(
			"HEAD is detached; checkout a branch before upgrading to %s",
			"当前处于游离 HEAD 状态，请先切换到分支后再升级至 %s",
			target.Version,
		)
	}

	if inProg := gitInProgressOp(ctx, gw.Path); inProg != "" {
		return gatewaySkipped, locale.Errorf(
			"a git %s is already in progress; finish or abort it before upgrading to %s",
			"当前存在未完成的 git %s 操作，请先完成或中止后再升级至 %s",
			inProg, target.Version,
		)
	}

	statusOut, err := runGitOutput(ctx, gw.Path, "status", "--porcelain")
	if err != nil {
		return gatewaySkipped, locale.Errorf("inspect git status: %w", "检查 Git 工作区状态失败：%w", err)
	}
	if statusOut != "" {
		return gatewaySkipped, locale.Errorf(
			"working tree has uncommitted changes; commit or stash them before upgrading to %s",
			"工作区存在未提交改动，请先提交或暂存后再升级至 %s",
			target.Version,
		)
	}

	relPath := gw.Binding.Path
	if rel, rerr := filepath.Rel(root, gw.Path); rerr == nil && rel != "" {
		relPath = filepath.ToSlash(rel)
	}
	manualHint := fmt.Sprintf("cd %s && git fetch %s %s && git merge FETCH_HEAD", relPath, target.Repo, target.Version)

	// Case 1: Linear history (official checkout or un-diverged branch) -> fast-forward.
	if gitIsAncestor(ctx, gw.Path, oldHEAD, target.Commit) {
		changedFiles := gitDiffNameOnly(ctx, gw.Path, oldHEAD, target.Commit)
		if dryRun {
			_, _ = fmt.Fprintf(out, lang.Text(
				"  - gateway: would fast-forward to %s (%s, %d file(s))\n",
				"  - gateway：预计快进升级至 %s（%s，涉及 %d 个文件）\n",
			), target.Version, shortTarget, len(changedFiles))
			return gatewayUpgraded, nil
		}
		_, _ = fmt.Fprintf(out, lang.Text(
			"  - gateway: fast-forwarding to %s (%s, %d file(s))\n",
			"  - gateway：正在快进升级至 %s（%s，涉及 %d 个文件）\n",
		), target.Version, shortTarget, len(changedFiles))
		if _, err := runGitOutput(ctx, gw.Path, "merge", "--ff-only", target.Commit); err != nil {
			return gatewaySkipped, locale.Errorf("fast-forward to %s: %w", "快进升级至 %s 失败：%w", target.Version, err)
		}
		if err := verifyGatewayBuild(ctx, root, m, plan, gw.Path); err != nil {
			_, _ = runGitOutput(ctx, gw.Path, "reset", "--hard", oldHEAD)
			return gatewaySkipped, locale.Errorf(
				"upgraded to %s but `go build ./...` failed (rolled back to %s): %w",
				"升级至 %s 后 `go build ./...` 编译失败（已自动回滚至 %s）：%w",
				target.Version, shortSHA(oldHEAD), err,
			)
		}
		return gatewayUpgraded, nil
	}

	// Case 2: Forked repository with local commits -> verify shared history & simulate 3-way merge.
	if _, err := runGitOutput(ctx, gw.Path, "merge-base", oldHEAD, target.Commit); err != nil {
		if shallow, serr := runGitOutput(ctx, gw.Path, "rev-parse", "--is-shallow-repository"); serr == nil && shallow == "true" {
			return gatewaySkipped, locale.Errorf(
				"repository is a shallow clone and cannot find a common ancestor with upstream %s (%s); run `cd %s && git fetch --unshallow` first",
				"当前网关仓库为浅克隆（shallow clone），无法找到与上游 %s（%s）的共同祖先；请先执行 `cd %s && git fetch --unshallow`",
				target.Version, shortTarget, relPath,
			)
		}
		return gatewaySkipped, locale.Errorf(
			"local history is unrelated to upstream %s (%s); merge manually if intended: %s",
			"本地提交历史与上游 %s（%s）无共同祖先，无法自动合并；如确需合并请手动执行：%s",
			target.Version, shortTarget, manualHint,
		)
	}

	conflicts, err := simulateThreeWayMerge(ctx, gw.Path, oldHEAD, target.Commit)
	if err != nil {
		return gatewaySkipped, locale.Errorf("simulate 3-way merge with %s: %w", "预演与 %s 的三方合并失败：%w", target.Version, err)
	}
	if len(conflicts) > 0 {
		const maxShown = 15
		shown := conflicts
		extra := 0
		if len(shown) > maxShown {
			extra = len(shown) - maxShown
			shown = shown[:maxShown]
		}
		var b strings.Builder
		for _, f := range shown {
			b.WriteString("\n      - ")
			b.WriteString(f)
		}
		if extra > 0 {
			_, _ = fmt.Fprintf(&b, lang.Text("\n      ... and %d more file(s)", "\n      …… 另有 %d 个冲突文件"), extra)
		}
		return gatewaySkipped, locale.Errorf(
			"cannot auto-merge upstream %s (%s): conflicts in %d file(s)%s\n    Merge manually (working tree left untouched): %s",
			"无法自动合并上游 %s（%s）：检测到 %d 个文件冲突%s\n    工作区未做任何改动，请手动合并并参考上游 MIGRATION.md：%s",
			target.Version, shortTarget, len(conflicts), b.String(), manualHint,
		)
	}

	if dryRun {
		_, _ = fmt.Fprintf(out, lang.Text(
			"  - gateway: would merge upstream %s (%s, clean 3-way merge)\n",
			"  - gateway：预计三方合并上游 %s（%s，预演无冲突）\n",
		), target.Version, shortTarget)
		return gatewayUpgraded, nil
	}

	_, _ = fmt.Fprintf(out, lang.Text(
		"  - gateway: merging upstream %s (%s)\n",
		"  - gateway：正在三方合并上游 %s（%s）\n",
	), target.Version, shortTarget)
	mergeMsg := fmt.Sprintf("chore(gateway): merge upstream %s (%s)", target.Version, shortTarget)
	if _, err := runGitOutput(ctx, gw.Path, "merge", "--no-ff", "--no-edit", "-m", mergeMsg, target.Commit); err != nil {
		_, _ = runGitOutput(ctx, gw.Path, "merge", "--abort")
		return gatewaySkipped, locale.Errorf(
			"merge upstream %s failed (aborted): %w\n    Merge manually: %s",
			"合并上游 %s 失败（已中止还原）：%w\n    请手动合并：%s",
			target.Version, err, manualHint,
		)
	}
	if err := verifyGatewayBuild(ctx, root, m, plan, gw.Path); err != nil {
		_, _ = runGitOutput(ctx, gw.Path, "reset", "--hard", oldHEAD)
		return gatewaySkipped, locale.Errorf(
			"merged upstream %s cleanly, but `go build ./...` failed (rolled back to %s): %w\n    Merge and adapt manually: %s",
			"已无冲突合并上游 %s，但 `go build ./...` 编译失败（已自动回滚至 %s）：%w\n    请手动合并并完成适配：%s",
			target.Version, shortSHA(oldHEAD), err, manualHint,
		)
	}
	return gatewayUpgraded, nil
}

func runGitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = mergeProcessEnv(os.Environ(), map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
	})
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return strings.TrimSpace(stdout.String()), fmt.Errorf("%w: %s", err, detail)
		}
		return strings.TrimSpace(stdout.String()), err
	}
	return strings.TrimSpace(stdout.String()), nil
}

func gitHasCommit(ctx context.Context, dir, commit string) bool {
	_, err := runGitOutput(ctx, dir, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

func gitIsAncestor(ctx context.Context, dir, ancestor, descendant string) bool {
	_, err := runGitOutput(ctx, dir, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

func gitDiffNameOnly(ctx context.Context, dir, from, to string) []string {
	out, err := runGitOutput(ctx, dir, "diff", "--name-only", from, to)
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func gitRemoteURL(ctx context.Context, dir, name string) (string, bool) {
	out, err := runGitOutput(ctx, dir, "remote", "get-url", name)
	if err != nil || out == "" {
		return "", false
	}
	return out, true
}

func gitFetchGatewayCommit(ctx context.Context, dir string, target gatewayUpgradeTarget) error {
	var sources []string
	if target.Repo == gatewayRepo {
		if upstream, ok := gitRemoteURL(ctx, dir, "upstream"); ok && upstream != target.Repo {
			sources = append(sources, upstream)
		}
	}
	sources = append(sources, target.Repo)

	var lastErr error
	for _, src := range sources {
		refs := []string{target.Commit}
		if target.Version != "" {
			refs = append(refs, "refs/tags/"+target.Version)
		}
		for _, ref := range refs {
			_, err := runGitOutput(ctx, dir, "-c", "protocol.ext.allow=never", "fetch", "--no-tags", "--", src, ref)
			if err == nil && gitHasCommit(ctx, dir, target.Commit) {
				return nil
			}
			if err != nil {
				lastErr = err
			}
		}
	}
	if lastErr != nil {
		return locale.Errorf(
			"fetch upstream %s (%s) failed: %w",
			"拉取上游网关 %s（%s）失败：%w",
			target.Version, shortSHA(target.Commit), lastErr,
		)
	}
	return locale.Errorf(
		"fetched upstream %s but commit %s was not found",
		"已拉取上游 %s，但未找到目标提交 %s",
		target.Version, shortSHA(target.Commit),
	)
}

// simulateThreeWayMerge checks whether merging targetCommit into head produces any conflicts
// without modifying the working tree or index. Uses in-memory `git merge-tree --write-tree`
// (Git 2.38+) with a clean `--no-commit` + `--abort` fallback on older Git versions.
func simulateThreeWayMerge(ctx context.Context, dir, head, targetCommit string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", "--name-only", "--no-messages", head, targetCommit)
	cmd.Dir = dir
	cmd.Env = mergeProcessEnv(os.Environ(), map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
	})
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
		case 1:
			return parseMergeTreeConflictNames(stdout.String()), nil
		case 129:
			// Older Git (< 2.38) without --write-tree: fall back to clean --no-commit + --abort.
			return simulateThreeWayMergeFallback(ctx, dir, targetCommit)
		}
	}
	return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
}

func parseMergeTreeConflictNames(stdout string) []string {
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	if len(lines) <= 1 {
		return []string{"(unknown conflict)"}
	}
	seen := map[string]bool{}
	var out []string
	// Line 0 is the resulting tree OID; subsequent non-empty lines list conflicted filenames.
	for _, line := range lines[1:] {
		name := strings.TrimSpace(line)
		if name == "" {
			break
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return []string{"(unknown conflict)"}
	}
	return out
}

func simulateThreeWayMergeFallback(ctx context.Context, dir, targetCommit string) ([]string, error) {
	_, mergeErr := runGitOutput(ctx, dir, "merge", "--no-commit", "--no-ff", targetCommit)
	defer func() {
		_, _ = runGitOutput(ctx, dir, "merge", "--abort")
	}()
	if mergeErr == nil {
		return nil, nil
	}
	out, err := runGitOutput(ctx, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, mergeErr
	}
	var conflicts []string
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			conflicts = append(conflicts, name)
		}
	}
	if len(conflicts) == 0 {
		return nil, mergeErr
	}
	return conflicts, nil
}

func gitInProgressOp(ctx context.Context, dir string) string {
	for _, item := range []struct{ ref, name string }{
		{"MERGE_HEAD", "merge"},
		{"REBASE_HEAD", "rebase"},
		{"CHERRY_PICK_HEAD", "cherry-pick"},
		{"REVERT_HEAD", "revert"},
	} {
		if _, err := runGitOutput(ctx, dir, "rev-parse", "--verify", "-q", item.ref); err == nil {
			return item.name
		}
	}
	return ""
}

func verifyGatewayBuild(ctx context.Context, root string, m Manifest, plan WorkspacePlan, gwPath string) error {
	if _, err := os.Stat(filepath.Join(gwPath, "go.mod")); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	goRoot, err := ResolveServiceGo(ctx, gwPath)
	if err != nil {
		return err
	}
	goBin := filepath.Join(goRoot, "bin", "go")
	if _, err := os.Stat(goBin + ".exe"); err == nil {
		goBin += ".exe"
	}

	gowork := "off"
	if wsGoWork := ResolveStackGoWork(root); wsGoWork != "off" {
		if f, err := parseServiceGoMod(gwPath); err == nil {
			if findExternalAPIPlaceholder(f) != "" || hasWorkspacePeerAPIDep(f, collectWorkspacePeerAPIModules(plan)) {
				gowork = wsGoWork
			}
		}
	}

	cmd := exec.CommandContext(ctx, goBin, "build", "./...")
	cmd.Dir = gwPath
	env := scaffold.ApplyGoProxyEnv(ctx, scaffold.ApplyContextProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, gowork)))
	if m.GoProxy != "" {
		env = mergeProcessEnv(env, map[string]string{"GOPROXY": m.GoProxy})
	}
	cmd.Env = env
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w\n%s", err, strings.TrimSpace(string(outBytes)))
	}
	return nil
}

func collectWorkspacePeerAPIModules(plan WorkspacePlan) map[string]bool {
	mods := map[string]bool{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		apiModPath := filepath.Join(s.Path, "api", "go.mod")
		if f, err := parseGoModFile(apiModPath); err == nil && f.Module != nil {
			mods[f.Module.Mod.Path] = true
		}
	}
	return mods
}

func parseGoModFile(path string) (*modfile.File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return modfile.Parse(path, b, nil)
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
