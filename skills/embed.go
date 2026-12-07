// Package skills embeds the project skills shipped with the CLI.
package skills

import _ "embed"

//go:embed goairix-cli/SKILL.md
var cliGuide string

// CLIGuide returns the standalone instructions installed in service and stack projects.
func CLIGuide() string { return cliGuide }
