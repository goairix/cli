// Command appsync compares the pinned app_commit in internal/scaffold/templates/manifest.json
// against a local checkout of github.com/goairix/app (default ../app) and optionally syncs pure blob files.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

type manifestDoc struct {
	Version   string `json:"version"`
	AppCommit string `json:"app_commit"`
	Catalog   struct {
		Components map[string]struct {
			Modules map[string]string `json:"modules"`
		} `json:"components"`
	} `json:"catalog"`
	Files []struct {
		Source string `json:"source"`
		Target string `json:"target"`
	} `json:"files"`
}

type layoutEntry struct {
	blob  string
	owner string
	check string
}

func main() {
	appDir := flag.String("app-dir", "../app", "path to local github.com/goairix/app checkout")
	syncBlobs := flag.Bool("sync", false, "copy modified pure blob files and app-config.yaml from app into templates")
	strict := flag.Bool("strict", false, "exit non-zero when app HEAD differs from pinned app_commit")
	flag.Parse()

	if err := run(*appDir, *syncBlobs, *strict); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(appDir string, syncBlobs, strict bool) error {
	manifestPath := filepath.Join("internal", "scaffold", "templates", "manifest.json")
	layoutPath := filepath.Join("internal", "scaffold", "testdata", "app-layout.tsv")
	appConfigFixture := filepath.Join("internal", "scaffold", "testdata", "app-config.yaml")

	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var m manifestDoc
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return err
	}

	rawLayout, err := os.ReadFile(layoutPath)
	if err != nil {
		return err
	}
	layout := map[string]layoutEntry{}
	lines := strings.Split(strings.TrimSpace(string(rawLayout)), "\n")
	for _, row := range lines[2:] {
		f := strings.Split(row, "\t")
		if len(f) == 4 {
			layout[f[3]] = layoutEntry{blob: f[0], owner: f[1], check: f[2]}
		}
	}

	headOut, err := exec.Command("git", "-C", appDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("read HEAD in %s: %w", appDir, err)
	}
	headCommit := strings.TrimSpace(string(headOut))

	treeOut, err := exec.Command("git", "-C", appDir, "ls-tree", "-r", "HEAD").Output()
	if err != nil {
		return fmt.Errorf("git ls-tree in %s: %w", appDir, err)
	}
	headTree := map[string]string{}
	for _, row := range strings.Split(strings.TrimSpace(string(treeOut)), "\n") {
		if row == "" {
			continue
		}
		meta, name, _ := strings.Cut(row, "\t")
		fields := strings.Fields(meta)
		if len(fields) >= 3 {
			headTree[name] = fields[2]
		}
	}

	targetToSource := map[string]string{}
	for _, f := range m.Files {
		targetToSource[f.Target] = f.Source
	}

	var changedBlobs, changedTemplates, addedFiles, removedFiles []string
	for name, blob := range headTree {
		prev, ok := layout[name]
		if !ok {
			addedFiles = append(addedFiles, name)
			continue
		}
		if prev.blob == blob {
			continue
		}
		switch prev.check {
		case "blob":
			changedBlobs = append(changedBlobs, name)
		case "full-blob", "path":
			changedTemplates = append(changedTemplates, name)
		}
	}
	for name := range layout {
		if _, ok := headTree[name]; !ok {
			removedFiles = append(removedFiles, name)
		}
	}
	slices.Sort(changedBlobs)
	slices.Sort(changedTemplates)
	slices.Sort(addedFiles)
	slices.Sort(removedFiles)

	fmt.Printf("Pinned app_commit: %s (template %s)\n", m.AppCommit, m.Version)
	fmt.Printf("Local  app HEAD  : %s (%s)\n", headCommit, appDir)

	drifted := headCommit != m.AppCommit || len(changedBlobs) > 0 || len(changedTemplates) > 0 || len(addedFiles) > 0 || len(removedFiles) > 0

	if !drifted {
		fmt.Println("Templates are fully aligned with local app HEAD.")
		return nil
	}

	printSection := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Printf("\n%s (%d):\n", title, len(items))
		for _, item := range items {
			fmt.Printf("  - %s\n", item)
		}
	}
	printSection("Changed pure blob files (auto-syncable with --sync)", changedBlobs)
	printSection("Changed templated files (review diff against .tmpl)", changedTemplates)
	printSection("Added files in app (classify in app-layout.tsv)", addedFiles)
	printSection("Removed files in app", removedFiles)

	// Check go.mod module version drift against manifest.json component pins.
	if appGoMod, err := os.ReadFile(filepath.Join(appDir, "go.mod")); err == nil {
		if mf, err := modfile.Parse("go.mod", appGoMod, nil); err == nil {
			appReqs := map[string]string{}
			for _, r := range mf.Require {
				appReqs[r.Mod.Path] = r.Mod.Version
			}
			var depDiffs []string
			for comp, cfg := range m.Catalog.Components {
				for mod, pinned := range cfg.Modules {
					if cur, ok := appReqs[mod]; ok && cur != pinned {
						depDiffs = append(depDiffs, fmt.Sprintf("[%s] %s: %s -> %s", comp, mod, pinned, cur))
					}
				}
			}
			slices.Sort(depDiffs)
			printSection("Dependency version changes in app/go.mod", depDiffs)
		}
	}

	// Check configs/config.yaml vs testdata/app-config.yaml.
	appCfg, err1 := os.ReadFile(filepath.Join(appDir, "configs", "config.yaml"))
	fixCfg, err2 := os.ReadFile(appConfigFixture)
	configChanged := err1 == nil && err2 == nil && !bytes.Equal(appCfg, fixCfg)
	if configChanged {
		fmt.Println("\nconfigs/config.yaml differs from testdata/app-config.yaml")
	}

	if syncBlobs {
		synced := 0
		for _, target := range changedBlobs {
			srcRel, ok := targetToSource[target]
			if !ok {
				continue
			}
			data, err := os.ReadFile(filepath.Join(appDir, filepath.FromSlash(target)))
			if err != nil {
				return err
			}
			dst := filepath.Join("internal", "scaffold", "templates", filepath.FromSlash(srcRel))
			if err := os.WriteFile(dst, data, 0644); err != nil {
				return err
			}
			synced++
		}
		if configChanged {
			if err := os.WriteFile(appConfigFixture, appCfg, 0644); err != nil {
				return err
			}
			fmt.Println("Updated testdata/app-config.yaml")
		}
		fmt.Printf("\nSynced %d pure blob file(s). Review templated/added files, update manifest.json & app-layout.tsv, then run `make check-baseline`.\n", synced)
		return nil
	}

	if strict {
		return fmt.Errorf("app drift detected: pinned %s vs HEAD %s", m.AppCommit[:12], headCommit[:12])
	}
	return nil
}
