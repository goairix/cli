// Package skills embeds the project skills shipped with the CLI.
package skills

import (
	"embed"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed goairix-cli/SKILL.md goairix-cli/references/*.md
var cliSkillFS embed.FS

//go:embed goairix-cli/SKILL.md
var cliGuide string

// File describes one bundled skill file relative to the skill root directory.
type File struct {
	Path string
	Data []byte
}

// CLIGuide returns the standalone instructions installed in service and stack projects.
func CLIGuide() string { return cliGuide }

// CLISkillFiles returns every file bundled in the goairix-cli skill directory,
// sorted by slash-separated path relative to the skill root (for example "SKILL.md"
// and "references/commands.md").
func CLISkillFiles() []File {
	var files []File
	_ = fs.WalkDir(cliSkillFS, "goairix-cli", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, readErr := cliSkillFS.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		rel := strings.TrimPrefix(path.Clean(p), "goairix-cli/")
		files = append(files, File{Path: rel, Data: data})
		return nil
	})
	slices.SortFunc(files, func(a, b File) int {
		return strings.Compare(a.Path, b.Path)
	})
	return files
}
