package scaffold

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/skills"
)

const (
	// SkillDir is the repository-relative directory discovered by project-aware agents.
	SkillDir = ".agents/skills/goairix-cli"
	// SkillPath is the main entry file of the bundled goairix-cli skill.
	SkillPath = SkillDir + "/SKILL.md"
)

// SkillPaths returns all repository-relative paths installed for the bundled goairix-cli skill.
func SkillPaths() []string {
	bundled := skills.CLISkillFiles()
	paths := make([]string, 0, len(bundled))
	for _, f := range bundled {
		paths = append(paths, path.Join(SkillDir, f.Path))
	}
	return paths
}

// InstallSkill publishes the complete bundled skill (SKILL.md and references/) without replacing edited files.
func InstallSkill(root *os.Root) error {
	return InstallSkillWithOptions(root, false)
}

// InstallSkillWithOptions installs the bundled skill guide and its reference documents.
// When update is true, existing differing skill files are atomically replaced.
func InstallSkillWithOptions(root *os.Root, update bool) error {
	bundled := skills.CLISkillFiles()
	type pendingFile struct {
		target string
		data   []byte
	}
	var toWrite []pendingFile
	for _, f := range bundled {
		target := path.Join(SkillDir, f.Path)
		current, err := readState(root, target)
		if err != nil {
			return err
		}
		if current.Present {
			if sameTemplateText(current.Data, f.Data) {
				continue
			}
			if !update {
				return locale.Errorf("existing skill differs from bundled guide at %s (pass --update to replace)", "已有技能内容不同，已保留 %s（传入 --update 可覆盖升级）", target)
			}
		}
		toWrite = append(toWrite, pendingFile{target: target, data: f.Data})
	}
	if len(toWrite) == 0 {
		return nil
	}

	synced := map[string]bool{}
	for _, item := range toWrite {
		dir := path.Dir(item.target)
		if err := root.MkdirAll(dir, 0755); err != nil {
			return err
		}
		if err := writeSkillFile(root, item.target, item.data, update); err != nil {
			return err
		}
		synced[dir] = true
	}

	dirs := make([]string, 0, len(synced))
	for d := range synced {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	for _, d := range dirs {
		if err := SyncDirectory(root, d); err != nil {
			return err
		}
	}
	return nil
}

func writeSkillFile(root *os.Root, target string, data []byte, update bool) error {
	dir := path.Dir(target)
	tmp := path.Join(dir, ".goairix-skill-"+rand.Text())
	err := persist(root, tmp, data, 0644)
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	if err != nil {
		return err
	}
	if update {
		return root.Rename(tmp, target)
	}
	if err := root.Link(tmp, target); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		current, checkErr := readState(root, target)
		if checkErr != nil {
			return checkErr
		}
		if current.Present && sameTemplateText(current.Data, data) {
			return nil
		}
		if current.Present {
			return locale.Errorf("existing skill differs from bundled guide at %s (pass --update to replace)", "已有技能内容不同，已保留 %s（传入 --update 可覆盖升级）", target)
		}
		return err
	}
	return nil
}
