package scaffold

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/skills"
)

// SkillPath is the repository-relative location discovered by project-aware agents.
const SkillPath = ".agents/skills/goairix-cli/SKILL.md"

// InstallSkill publishes a complete guide without replacing an existing project file.
func InstallSkill(root *os.Root) error {
	return InstallSkillWithOptions(root, false)
}

// InstallSkillWithOptions installs the bundled skill guide.
// When update is true, an existing differing skill file is atomically replaced.
func InstallSkillWithOptions(root *os.Root, update bool) error {
	guide := []byte(skills.CLIGuide())
	installed := func() (bool, error) {
		current, err := readState(root, SkillPath)
		if err != nil {
			return false, err
		}
		if current.Present && !sameTemplateText(current.Data, guide) {
			if update {
				return false, nil
			}
			return true, locale.Errorf("existing skill differs from bundled guide at %s (pass --update to replace)", "已有技能内容不同，已保留 %s（传入 --update 可覆盖升级）", SkillPath)
		}
		return current.Present, nil
	}
	if exists, err := installed(); exists || err != nil {
		return err
	}
	dir := path.Dir(SkillPath)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := path.Join(dir, ".goairix-skill-"+rand.Text())
	err := persist(root, tmp, guide, 0644)
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	if err != nil {
		return err
	}
	if update {
		if err := root.Rename(tmp, SkillPath); err != nil {
			return err
		}
		return SyncDirectory(root, dir)
	}
	if err := root.Link(tmp, SkillPath); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if exists, checkErr := installed(); exists || checkErr != nil {
			return checkErr
		}
		return err
	}
	return SyncDirectory(root, dir)
}
