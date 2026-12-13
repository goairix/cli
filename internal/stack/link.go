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

// LocalLink describes one active local go.mod replace link in a workspace service.
type LocalLink struct {
	Caller  string `json:"caller"`
	Module  string `json:"module"`
	RelPath string `json:"rel_path"`
}

// LinkOptions configures `goairix stack link`.
type LinkOptions struct {
	Unlink     bool
	Static     bool // explicitly write static grpcClients binding even when etcd discovery is enabled
	NoManifest bool
	NoTidy     bool
}

// ListLocalLinks scans every checked-out workspace service's go.mod for relative local replace directives.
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
	var links []LocalLink
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		f, err := parseServiceGoMod(s.Path)
		if err != nil {
			continue
		}
		for _, rep := range f.Replace {
			if rep.New.Version != "" {
				continue
			}
			links = append(links, LocalLink{
				Caller:  s.Alias,
				Module:  rep.Old.Path,
				RelPath: rep.New.Path,
			})
		}
	}
	return links, nil
}

// LinkPeerAPI wires or removes a local go.mod replace from caller to peer's api module,
// and optionally registers grpcClients.<peer> in goairix.stack.yaml.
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
		if !removed {
			_, _ = fmt.Fprintf(out, lang.Text("%s has no local replace for %s.\n", "%s 中没有指向 %s 的本地 replace。\n"), caller, peerAPIMod)
			return nil
		}
		formatted, err := callerFile.Format()
		if err != nil {
			return err
		}
		if err := os.WriteFile(callerModPath, formatted, 0644); err != nil {
			return err
		}
		_ = SyncWorkspaceAgentDocs(root)
		_, _ = fmt.Fprintf(out, lang.Text("Removed local replace %s from %s/go.mod.\n", "已从 %s/go.mod 移除本地 replace：%s。\n"), caller, peerAPIMod)
		return nil
	}

	relAPI, err := filepath.Rel(callerPlan.Path, filepath.Join(peerPlan.Path, "api"))
	if err != nil {
		return err
	}
	relAPI = filepath.ToSlash(relAPI)
	if !strings.HasPrefix(relAPI, ".") {
		relAPI = "./" + relAPI
	}

	hasRequire := false
	for _, req := range callerFile.Require {
		if req.Mod.Path == peerAPIMod {
			hasRequire = true
			break
		}
	}
	if !hasRequire {
		if err := callerFile.AddRequire(peerAPIMod, "v0.0.0"); err != nil {
			return err
		}
	}
	if err := callerFile.AddReplace(peerAPIMod, "", relAPI, ""); err != nil {
		return err
	}
	formatted, err := callerFile.Format()
	if err != nil {
		return err
	}
	if err := os.WriteFile(callerModPath, formatted, 0644); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, lang.Text("Linked %s -> %s (%s => %s)\n", "已链接 %s -> %s（%s => %s）\n"), caller, peer, peerAPIMod, relAPI)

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

	if !opts.NoTidy {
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
		if outBytes, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go mod tidy (%s): %w\n%s", caller, err, string(outBytes))
		}
	}
	_ = SyncWorkspaceAgentDocs(root)
	return nil
}
