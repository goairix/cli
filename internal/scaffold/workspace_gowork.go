package scaffold

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

// stageWorkspaceGoWorkReplaces temporarily injects replace directives into candidate/go.mod
// for peer modules resolved by an enclosing go.work that lists canonical.
// This lets go mod tidy, wire, go build, and go test succeed inside the isolated candidate
// directory (even when GOWORK=off or a peer api module is an unreleased v0.0.0 placeholder),
// and the returned cleanup removes every injected replace before candidate files are committed.
func stageWorkspaceGoWorkReplaces(canonical, candidate string) (func() error, error) {
	noop := func() error { return nil }
	peers := resolveWorkspaceGoWorkPeers(canonical)
	if len(peers) == 0 {
		return noop, nil
	}

	modPath := filepath.Join(candidate, "go.mod")
	raw, err := os.ReadFile(modPath)
	if err != nil {
		return noop, nil
	}
	f, err := modfile.Parse(modPath, raw, nil)
	if err != nil || f.Module == nil {
		return noop, nil
	}
	ownMod := f.Module.Mod.Path

	existingReplaces := make(map[string]bool, len(f.Replace))
	for _, rep := range f.Replace {
		existingReplaces[rep.Old.Path] = true
	}

	var injected []string
	for _, req := range f.Require {
		p := req.Mod.Path
		if p == ownMod || existingReplaces[p] {
			continue
		}
		peerDir, ok := peers[p]
		if !ok {
			continue
		}
		if err := f.AddReplace(p, "", peerDir, ""); err != nil {
			return noop, err
		}
		existingReplaces[p] = true
		injected = append(injected, p)
	}
	if len(injected) == 0 {
		return noop, nil
	}

	formatted, err := f.Format()
	if err != nil {
		return noop, err
	}
	info, err := os.Stat(modPath)
	if err != nil {
		return noop, err
	}
	if err := os.WriteFile(modPath, formatted, info.Mode().Perm()); err != nil {
		return noop, err
	}

	cleanup := func() error {
		curRaw, err := os.ReadFile(modPath)
		if err != nil {
			return err
		}
		curFile, err := modfile.Parse(modPath, curRaw, nil)
		if err != nil {
			return err
		}
		for _, p := range injected {
			if err := curFile.DropReplace(p, ""); err != nil {
				return err
			}
		}
		curFile.Cleanup()
		out, err := curFile.Format()
		if err != nil {
			return err
		}
		return os.WriteFile(modPath, out, info.Mode().Perm())
	}
	return cleanup, nil
}

// resolveWorkspaceGoWorkPeers finds the nearest enclosing go.work that explicitly uses
// canonical and returns a map of sibling module path -> canonical filesystem directory.
func resolveWorkspaceGoWorkPeers(canonical string) map[string]string {
	dir := filepath.Dir(canonical)
	for {
		workPath := filepath.Join(dir, "go.work")
		if raw, err := os.ReadFile(workPath); err == nil {
			wf, err := modfile.ParseWork(workPath, raw, nil)
			if err == nil && wf != nil {
				var resolvedDirs []string
				containsSelf := false
				for _, u := range wf.Use {
					target := u.Path
					if !filepath.IsAbs(target) {
						target = filepath.Join(dir, filepath.FromSlash(target))
					}
					if eval, err := filepath.EvalSymlinks(target); err == nil {
						target = eval
					} else if abs, err := filepath.Abs(target); err == nil {
						target = abs
					}
					if target == canonical {
						containsSelf = true
					}
					resolvedDirs = append(resolvedDirs, target)
				}
				if containsSelf {
					peers := make(map[string]string)
					for _, peerDir := range resolvedDirs {
						if peerDir == canonical || strings.HasPrefix(peerDir, canonical+string(filepath.Separator)) {
							continue
						}
						modRaw, err := os.ReadFile(filepath.Join(peerDir, "go.mod"))
						if err != nil {
							continue
						}
						if mp := modfile.ModulePath(modRaw); mp != "" {
							peers[mp] = peerDir
						}
					}
					return peers
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
