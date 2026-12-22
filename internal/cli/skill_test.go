package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/skills"
)

func TestSkillInstallInExistingDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "existing")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const relative = ".agents/skills/goairix-cli/SKILL.md"
	install := func(cwd string, args ...string) error {
		t.Helper()
		return Run(t.Context(), cwd, append([]string{"skill", "install"}, args...), nil, &bytes.Buffer{}, false)
	}
	if err := install(root, "--dir", "existing"); err != nil {
		t.Fatal(err)
	}
	if err := install(dir); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, relative))
	if err != nil || !bytes.Contains(body, []byte("name: goairix-cli\n")) {
		t.Fatalf("invalid installed skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, relative), []byte("team guide"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(dir); err == nil {
		t.Fatal("expected a conflict for the edited skill")
	}
	if got, err := os.ReadFile(filepath.Join(dir, relative)); err != nil || string(got) != "team guide" {
		t.Fatalf("overwrote team guide: %v", err)
	}
	if err := install(dir, "--update"); err != nil {
		t.Fatalf("skill install --update failed: %v", err)
	}
	if updated, err := os.ReadFile(filepath.Join(dir, relative)); err != nil || !bytes.Contains(updated, []byte("name: goairix-cli\n")) {
		t.Fatalf("--update did not replace skill: %v", err)
	}
	// Verify bundled reference documents are installed, conflict-protected, and updated on --update.
	refRelative := ".agents/skills/goairix-cli/references/commands.md"
	refFull := filepath.Join(dir, filepath.FromSlash(refRelative))
	if _, err := os.Stat(refFull); err != nil {
		t.Fatalf("missing bundled reference %s: %v", refRelative, err)
	}
	if err := os.WriteFile(refFull, []byte("custom ref"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(dir); err == nil {
		t.Fatal("expected a conflict for edited reference file")
	}
	if err := install(dir, "--update"); err != nil {
		t.Fatalf("skill install --update failed to refresh reference: %v", err)
	}
	if refreshed, err := os.ReadFile(refFull); err != nil || string(refreshed) == "custom ref" {
		t.Fatalf("--update did not replace reference file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote outside the selected project", err)
	}
}

func TestBundledSkillCoversAllCommandsAndComponents(t *testing.T) {
	files := skills.CLISkillFiles()
	if len(files) < 2 {
		t.Fatalf("expected SKILL.md plus references/, got %d file(s)", len(files))
	}

	byPath := make(map[string]string, len(files))
	var combined strings.Builder
	for _, f := range files {
		byPath[f.Path] = string(f.Data)
		combined.Write(f.Data)
		combined.WriteByte('\n')
	}
	allText := combined.String()

	guide, ok := byPath["SKILL.md"]
	if !ok {
		t.Fatal("bundled skill missing SKILL.md")
	}
	if lines := strings.Count(guide, "\n"); lines > 300 {
		t.Fatalf("SKILL.md should stay concise (<= 300 lines for progressive disclosure), got %d lines", lines)
	}

	// Verify every references/*.md link in SKILL.md resolves to an embedded file.
	refLinkRe := regexp.MustCompile(`\(references/[a-z0-9_-]+\.md\)`)
	links := refLinkRe.FindAllString(guide, -1)
	if len(links) == 0 {
		t.Fatal("SKILL.md should reference bundled references/*.md files")
	}
	for _, raw := range links {
		rel := strings.TrimSuffix(strings.TrimPrefix(raw, "("), ")")
		if _, exists := byPath[rel]; !exists {
			t.Errorf("SKILL.md links to missing bundled file %q", rel)
		}
	}

	// Verify every command in commandSpecs is documented in the bundled skill.
	for cmd := range commandSpecs {
		if strings.HasPrefix(cmd, "completion ") {
			continue
		}
		needle := "goairix " + cmd
		// Parent commands that list subcommands compactly (e.g. `goairix stack go [status|list|...]`)
		// are checked by either exact phrase or parent + subcommand token.
		if strings.Contains(allText, needle) {
			continue
		}
		if strings.HasPrefix(cmd, "stack go ") {
			sub := strings.TrimPrefix(cmd, "stack go ")
			if strings.Contains(allText, "goairix stack go "+sub) || (strings.Contains(allText, "goairix stack go [") && strings.Contains(allText, sub)) {
				continue
			}
		}
		t.Errorf("command %q is not documented in bundled goairix-cli skill", needle)
	}

	// Verify every component and alias in the embedded template catalog is documented.
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	for comp := range pack.Catalog.Components {
		if !strings.Contains(allText, "`"+comp+"`") {
			t.Errorf("component %q is not documented in bundled goairix-cli skill", comp)
		}
	}
	for alias := range pack.Catalog.Aliases {
		if !strings.Contains(allText, "`"+alias+"`") {
			t.Errorf("component alias %q is not documented in bundled goairix-cli skill", alias)
		}
	}

	// Verify generated service AGENTS.md explicitly guides AI Agents to use the bundled CLI skill.
	proj, err := scaffold.NewProject(pack, "demo", "example.com/team/demo", []string{"http", "health"})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	agentsDoc := string(rendered["AGENTS.md"].Data)
	for _, want := range []string{".agents/skills/goairix-cli/SKILL.md", "goairix context --json", "goairix skill install --update"} {
		if !strings.Contains(agentsDoc, want) {
			t.Errorf("rendered service AGENTS.md missing %q", want)
		}
	}
}

func TestSkillInstallRejectsEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"skill", "install", "--dir="}, {"--lang=zh", "skill", "install", "--dir", ""}} {
		err := Run(t.Context(), root, args, nil, &bytes.Buffer{}, false)
		if err == nil || !strings.Contains(err.Error(), "--dir") {
			t.Errorf("expected an error identifying --dir, got %v", err)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("empty --dir changed the working directory: %v (%v)", entries, err)
	}
}

func TestSkillConcurrentInstall(t *testing.T) {
	root := t.TempDir()
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			results <- Run(t.Context(), root, []string{"skill", "install"}, nil, &bytes.Buffer{}, false)
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
}

func TestSkillInstallRefusesLinkedSkillsDirectory(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".agents")); err != nil {
		t.Fatal(err)
	}
	err := Run(t.Context(), root, []string{"skill", "install"}, nil, &bytes.Buffer{}, false)
	if err == nil || !strings.Contains(err.Error(), ".agents") {
		t.Fatalf("expected a path error, got %v", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote through link", entries, err)
	}
}
