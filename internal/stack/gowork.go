package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// GoWorkFile is the workspace-root Go workspace file managed by goairix stack.
const GoWorkFile = "go.work"

// ResolveStackGoWork returns the absolute path to <root>/go.work when present,
// or "off" otherwise so builds never pick up an unrelated ancestor go.work.
func ResolveStackGoWork(root string) string {
	if root == "" {
		return "off"
	}
	p := filepath.Join(root, GoWorkFile)
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	return "off"
}

// ResolveServiceStackGoWork returns the workspace go.work path for s,
// or "off" when goWork: false is configured on the service or no go.work exists.
func ResolveServiceStackGoWork(root string, s Service) string {
	if !s.GoWorkEnabled() {
		return "off"
	}
	return ResolveStackGoWork(root)
}

// resolveServiceGoWork checks whether serviceDir belongs to a goairix stack
// workspace that has a managed go.work file. Outside a stack, returns "off".
func resolveServiceGoWork(serviceDir string) string {
	cur, err := filepath.Abs(serviceDir)
	if err != nil {
		return "off"
	}
	canonService, _ := canonicalPath(cur)
	for range 3 {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		if _, err := os.Stat(filepath.Join(parent, ManifestFile)); err == nil {
			if m, loadErr := Load(parent); loadErr == nil && canonService != "" {
				for _, s := range m.Services {
					if target, err := canonicalPath(servicePath(parent, s.Path)); err == nil && target == canonService {
						return ResolveServiceStackGoWork(parent, s)
					}
				}
			}
			return ResolveStackGoWork(parent)
		}
		cur = parent
	}
	return "off"
}

// SyncWorkspaceGoWork generates or updates <root>/go.work with every checked-out
// workspace service module, its api/ sub-module, and the managed gateway module,
// and ensures go.work / go.work.sum are listed in the workspace root .gitignore.
func SyncWorkspaceGoWork(root string) (string, []string, error) {
	real, err := checkStackDirectory(root)
	if err != nil {
		return "", nil, err
	}
	m, err := Load(real)
	if err != nil {
		return "", nil, err
	}
	plan, err := PreviewPlan(real, m)
	if err != nil {
		return "", nil, err
	}

	type remoteReplace struct {
		newPath    string
		newVersion string
	}
	var useDirs []string
	seen := map[string]bool{}
	workspaceModules := map[string]bool{}
	remoteReplaces := map[string]remoteReplace{}
	maxGo := ""
	recordDir := func(absDir string) {
		modPath := filepath.Join(absDir, "go.mod")
		raw, err := os.ReadFile(modPath)
		if err != nil {
			return
		}
		if f, err := modfile.Parse(modPath, raw, nil); err == nil {
			if f.Module != nil && f.Module.Mod.Path != "" {
				workspaceModules[f.Module.Mod.Path] = true
			}
			if f.Go != nil {
				v := strings.TrimSpace(f.Go.Version)
				if v != "" && semver.IsValid("v"+v) {
					if maxGo == "" || semver.Compare("v"+v, "v"+maxGo) > 0 {
						maxGo = v
					}
				}
			}
			for _, rep := range f.Replace {
				// Reconcile versioned remote replaces (e.g. private vanity module -> gitlab.corp/... vX.Y.Z)
				// into go.work so Go MVS across workspace modules resolves consistently.
				if rep.New.Version == "" || rep.Old.Path == "" {
					continue
				}
				cur, ok := remoteReplaces[rep.Old.Path]
				if !ok || compareModVersion(rep.New.Version, cur.newVersion) > 0 {
					remoteReplaces[rep.Old.Path] = remoteReplace{
						newPath:    rep.New.Path,
						newVersion: rep.New.Version,
					}
				}
			}
		}
		rel, err := filepath.Rel(real, absDir)
		if err != nil {
			return
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, ".") {
			rel = "./" + rel
		}
		if !seen[rel] {
			seen[rel] = true
			useDirs = append(useDirs, rel)
		}
	}

	if plan.Gateway != nil && !plan.Gateway.PendingClone {
		recordDir(plan.Gateway.Path)
	}
	for _, s := range plan.Services {
		if s.PendingClone || !s.Binding.GoWorkEnabled() {
			continue
		}
		recordDir(s.Path)
		recordDir(filepath.Join(s.Path, "api"))
	}
	for _, modRel := range m.Modules {
		target, err := canonicalPath(servicePath(real, strings.TrimSpace(modRel)))
		if err != nil {
			continue
		}
		if _, err := serviceRelativePath(real, target); err != nil {
			continue
		}
		if err := checkAttachmentAncestors(target, real); err != nil {
			continue
		}
		recordDir(target)
	}
	slices.Sort(useDirs)

	workPath := filepath.Join(real, GoWorkFile)
	if len(useDirs) == 0 {
		_ = os.Remove(workPath)
		return "", nil, nil
	}
	if m.GoVersion != "" {
		v := strings.TrimPrefix(m.EffectiveGoVersion(), "go")
		if v != "" && semver.IsValid("v"+v) {
			if maxGo == "" || semver.Compare("v"+v, "v"+maxGo) > 0 {
				maxGo = v
			}
		}
	}
	if maxGo == "" {
		maxGo = strings.TrimPrefix(minimumGo, "go")
	}

	wf, err := modfile.ParseWork(workPath, nil, nil)
	if err != nil {
		return "", nil, fmt.Errorf("init go.work: %w", err)
	}
	if err := wf.AddGoStmt(maxGo); err != nil {
		return "", nil, fmt.Errorf("build go.work: %w", err)
	}
	for _, d := range useDirs {
		if err := wf.AddUse(d, ""); err != nil {
			return "", nil, fmt.Errorf("add use %s to go.work: %w", d, err)
		}
	}
	var replaceKeys []string
	for oldPath := range remoteReplaces {
		if !workspaceModules[oldPath] {
			replaceKeys = append(replaceKeys, oldPath)
		}
	}
	slices.Sort(replaceKeys)
	for _, oldPath := range replaceKeys {
		rep := remoteReplaces[oldPath]
		if err := wf.AddReplace(oldPath, "", rep.newPath, rep.newVersion); err != nil {
			return "", nil, fmt.Errorf("add replace %s to go.work: %w", oldPath, err)
		}
	}
	wf.Cleanup()
	formatted := modfile.Format(wf.Syntax)
	header := "// Code generated by goairix stack for local multi-service development. Do not commit.\n\n"
	if err := os.WriteFile(workPath, append([]byte(header), formatted...), 0644); err != nil {
		return "", nil, err
	}
	_ = ensureWorkspaceGitignore(real, "go.work", "go.work.sum")
	return workPath, useDirs, nil
}
