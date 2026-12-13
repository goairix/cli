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

	"github.com/goairix/cli/internal/locale"
)

// LocalLink describes one cross-service api contract link inside the workspace.
type LocalLink struct {
	Caller        string `json:"caller"`
	Peer          string `json:"peer,omitempty"`
	Module        string `json:"module"`
	Version       string `json:"version,omitempty"`
	RelPath       string `json:"rel_path"`
	ViaGoWork     bool   `json:"via_go_work,omitempty"`
	LegacyReplace bool   `json:"legacy_replace,omitempty"`
}

// LinkOptions configures `goairix stack link`.
type LinkOptions struct {
	Unlink     bool
	Static     bool // explicitly write static grpcClients binding even when etcd discovery is enabled
	NoManifest bool
	NoTidy     bool
}

// ListLocalLinks scans checked-out workspace services for cross-service api contract
// links (resolved via workspace go.work) as well as any legacy cross-repo replace lines.
func ListLocalLinks(root string) ([]LocalLink, error) {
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

	type peerAPI struct {
		alias  string
		apiDir string
	}
	apiByMod := map[string]peerAPI{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		apiDir := filepath.Join(s.Path, "api")
		raw, err := os.ReadFile(filepath.Join(apiDir, "go.mod"))
		if err != nil {
			continue
		}
		if mf, err := modfile.Parse(filepath.Join(apiDir, "go.mod"), raw, nil); err == nil && mf.Module != nil {
			apiByMod[mf.Module.Mod.Path] = peerAPI{alias: s.Alias, apiDir: apiDir}
		}
	}

	hasGoWork := ResolveStackGoWork(root) != "off"
	var links []LocalLink
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		f, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		ownMod := ""
		if f.Module != nil {
			ownMod = f.Module.Mod.Path
		}
		legacyByMod := map[string]string{}
		for _, rep := range f.Replace {
			if rep.New.Version == "" && isEscapingLocalPath(rep.New.Path) {
				legacyByMod[rep.Old.Path] = rep.New.Path
			}
		}
		seen := map[string]bool{}
		for _, req := range f.Require {
			peer, ok := apiByMod[req.Mod.Path]
			if !ok || peer.alias == s.Alias || req.Mod.Path == ownMod+"/api" {
				continue
			}
			seen[req.Mod.Path] = true
			rel, _ := filepath.Rel(root, peer.apiDir)
			rel = filepath.ToSlash(rel)
			if !strings.HasPrefix(rel, ".") {
				rel = "./" + rel
			}
			legacyPath, isLegacy := legacyByMod[req.Mod.Path]
			if isLegacy {
				rel = legacyPath
			}
			links = append(links, LocalLink{
				Caller:        s.Alias,
				Peer:          peer.alias,
				Module:        req.Mod.Path,
				Version:       req.Mod.Version,
				RelPath:       rel,
				ViaGoWork:     hasGoWork && !isLegacy,
				LegacyReplace: isLegacy,
			})
		}
		for mod, repPath := range legacyByMod {
			if seen[mod] {
				continue
			}
			peer := apiByMod[mod]
			links = append(links, LocalLink{
				Caller:        s.Alias,
				Peer:          peer.alias,
				Module:        mod,
				RelPath:       repPath,
				LegacyReplace: true,
			})
		}
	}
	return links, nil
}

// LinkPeerAPI wires or removes a cross-service api contract link using workspace go.work
// (never writing cross-repo replace directives into the caller's go.mod).
func LinkPeerAPI(ctx context.Context, root, caller, peer string, opts LinkOptions, lang locale.Language, out io.Writer) error {
	if caller == peer {
		return locale.Errorf("cannot link service %q to itself", "不能将服务 %q 链接到自身", caller)
	}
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
	var callerPlan, peerPlan ServicePlan
	var foundCaller, foundPeer bool
	for _, s := range plan.Services {
		if s.Alias == caller {
			callerPlan, foundCaller = s, true
		}
		if s.Alias == peer {
			peerPlan, foundPeer = s, true
		}
	}
	if !foundCaller {
		return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", caller)
	}
	if !foundPeer {
		return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", peer)
	}
	if callerPlan.PendingClone {
		return locale.Errorf("service %q is not cloned locally yet; run `goairix stack sync` first", "服务 %q 尚未克隆到本地，请先运行 `goairix stack sync`", caller)
	}
	if peerPlan.PendingClone {
		return locale.Errorf("service %q is not cloned locally yet; run `goairix stack sync` first", "服务 %q 尚未克隆到本地，请先运行 `goairix stack sync`", peer)
	}

	peerAPIModPath := filepath.Join(peerPlan.Path, "api", "go.mod")
	peerAPIB, err := os.ReadFile(peerAPIModPath)
	if err != nil {
		return locale.Errorf(
			"peer service %q does not have api/go.mod (enable grpc-server in %s first)",
			"目标服务 %q 没有 api/go.mod（请先在 %s 中启用 grpc-server 组件）",
			peer, peer,
		)
	}
	peerAPIFile, err := modfile.Parse(peerAPIModPath, peerAPIB, nil)
	if err != nil || peerAPIFile.Module == nil {
		return fmt.Errorf("parse %s: %w", peerAPIModPath, err)
	}
	peerAPIMod := peerAPIFile.Module.Mod.Path

	callerModPath := filepath.Join(callerPlan.Path, "go.mod")
	callerFile, err := parseServiceGoMod(callerPlan.Path)
	if err != nil {
		return fmt.Errorf("services.%s: %w", caller, err)
	}

	if opts.Unlink {
		removed := false
		for _, rep := range slices.Clone(callerFile.Replace) {
			if rep.Old.Path == peerAPIMod && rep.New.Version == "" {
				if err := callerFile.DropReplace(rep.Old.Path, rep.Old.Version); err != nil {
					return err
				}
				removed = true
			}
		}
		for _, req := range slices.Clone(callerFile.Require) {
			if req.Mod.Path == peerAPIMod {
				if err := callerFile.DropRequire(req.Mod.Path); err != nil {
					return err
				}
				removed = true
			}
		}
		if !removed {
			_, _ = fmt.Fprintf(out, lang.Text("%s has no link to %s.\n", "%s 中没有指向 %s 的契约关联。\n"), caller, peerAPIMod)
			return nil
		}
		formatted, err := callerFile.Format()
		if err != nil {
			return err
		}
		if err := os.WriteFile(callerModPath, formatted, 0644); err != nil {
			return err
		}
		_, _, _ = SyncWorkspaceGoWork(root)
		_ = SyncWorkspaceAgentDocs(root)
		_, _ = fmt.Fprintf(out, lang.Text("Unlinked %s -> %s (%s).\n", "已解除 %s -> %s（%s）的契约关联。\n"), caller, peer, peerAPIMod)
		return nil
	}

	// Clean up any legacy escaping local replace so caller/go.mod never contains workspace-relative paths.
	for _, rep := range slices.Clone(callerFile.Replace) {
		if rep.Old.Path == peerAPIMod && rep.New.Version == "" && isEscapingLocalPath(rep.New.Path) {
			_ = callerFile.DropReplace(rep.Old.Path, rep.Old.Version)
		}
	}

	// Prefer the peer's latest released api/v* tag; fall back to v0.0.0 dev placeholder (resolved by go.work).
	latestTag, latestVer, _ := LatestProtoAPIVersion(peerPlan.Path)
	reqVer := latestVer
	if reqVer == "" {
		reqVer = "v0.0.0"
	}

	if err := callerFile.AddRequire(peerAPIMod, reqVer); err != nil {
		return err
	}
	formatted, err := callerFile.Format()
	if err != nil {
		return err
	}
	if err := os.WriteFile(callerModPath, formatted, 0644); err != nil {
		return err
	}

	workPath, _, err := SyncWorkspaceGoWork(root)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, lang.Text(
		"Linked %s -> %s (%s %s via workspace %s — no replace added to %s/go.mod)\n",
		"已链接 %s -> %s（%s %s，通过工作区 %s 解析，未向 %s/go.mod 写入本地 replace）\n",
	), caller, peer, peerAPIMod, reqVer, filepath.Base(workPath), caller)

	if latestTag == "" {
		if lang == locale.Chinese {
			_, _ = fmt.Fprintf(out,
				"提示：%s 尚未发布 `api/v*` 契约标签，本地开发通过 go.work 使用 `v0.0.0` 占位；\n合入主干或 CI 构建前，请先在 %s 执行 `goairix proto release` 打标，再在工作区运行 `goairix stack proto sync` 升级版本。\n",
				peer, peer,
			)
		} else {
			_, _ = fmt.Fprintf(out,
				"Note: %s has no released `api/v*` tag yet, so `v0.0.0` is used locally via go.work.\nBefore pushing %s to CI/production, run `goairix proto release` in %s and then `goairix stack proto sync`.\n",
				peer, caller, peer,
			)
		}
	}

	if m.EtcdEnabled() && !opts.Static {
		_, _ = fmt.Fprintf(out, lang.Text(
			"Tip: local etcd registry is enabled — call `clients.Dial(\"%s.<Service>\")` directly with zero config (pass `--static` to pin a fixed grpcClients target).\n",
			"提示：当前工作区已开启本地 etcd 注册中心，业务代码可直接 `clients.Dial(\"%s.<Service>\")` 零配置发现，无需写 grpcClients（如需固定直连可加 `--static`）。\n",
		), peerPlan.Name)
	} else if !opts.NoManifest {
		svc := m.Services[caller]
		alreadyBound := false
		for _, gt := range svc.GRPCClients {
			if gt.Target == peer {
				alreadyBound = true
				break
			}
		}
		if !alreadyBound {
			if svc.GRPCClients == nil {
				svc.GRPCClients = map[string]GRPCTarget{}
			}
			svc.GRPCClients[peer] = GRPCTarget{Target: peer}
			m.Services[caller] = svc
			raw, err := marshalYAML2(m)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, lang.Text("Registered grpcClients.%s -> %s in %s.\n", "已自动登记 grpcClients.%s -> %s 到 %s。\n"), peer, peer, ManifestFile)
		}
	}

	// Only run go mod tidy when a real released version is required; go mod tidy ignores go.work
	// and would fail trying to fetch an unreleased v0.0.0 placeholder from the network.
	if !opts.NoTidy && reqVer != "v0.0.0" {
		goRoot, err := ResolveServiceGo(ctx, callerPlan.Path)
		if err != nil {
			return err
		}
		goBin := filepath.Join(goRoot, "bin", "go")
		if _, err := os.Stat(goBin + ".exe"); err == nil {
			goBin += ".exe"
		}
		cmd := exec.CommandContext(ctx, goBin, "mod", "tidy")
		cmd.Dir = callerPlan.Path
		env := map[string]string{"GOWORK": "off", "GOTOOLCHAIN": "local"}
		if m.GoProxy != "" {
			env["GOPROXY"] = m.GoProxy
		}
		cmd.Env = mergeProcessEnv(os.Environ(), env)
		if _, err := cmd.CombinedOutput(); err != nil {
			// If the peer's api/vX.Y.Z tag has only been created locally and not pushed yet,
			// go mod tidy (which ignores go.work) cannot download it yet; warn cleanly instead of failing.
			_, _ = fmt.Fprintf(out, lang.Text(
				"Note: skipped `go mod tidy` (%s is not published to remote yet; workspace go.work resolves it locally — run `go mod tidy` after pushing %s).\n",
				"提示：已跳过 `go mod tidy`（%s 尚未推送到远端，本地已由工作区 go.work 接管解析；推送 %s 后可再执行 `go mod tidy`）。\n",
			), peerAPIMod+"@"+reqVer, latestTag)
		}
	}
	_ = SyncWorkspaceAgentDocs(root)
	return nil
}
