// Package scaffold creates and extends projects using their locked template packs.
package scaffold

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/module"
)

// Version identifies the CLI that writes a new project record.
const Version = "v0.1.0"

// TemplateLock identifies the exact archive and upstream layout used at creation.
type TemplateLock struct {
	Version   string `yaml:"version" json:"version"`
	SHA256    string `yaml:"sha256" json:"sha256"`
	AppCommit string `yaml:"app_commit" json:"app_commit"`
}

// Project is the versioned, user-owned generation record.
type Project struct {
	SchemaVersion int          `yaml:"schema_version"`
	CLIVersion    string       `yaml:"cli_version"`
	Name          string       `yaml:"name"`
	Module        string       `yaml:"module"`
	Components    []string     `yaml:"components"`
	Template      TemplateLock `yaml:"template"`
}

var validName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// Validate checks user-controlled directory and Go module names before filesystem access.
func (p Project) Validate() error {
	if len(p.Name) > 100 || !validName.MatchString(p.Name) || !filepath.IsLocal(p.Name) {
		return fmt.Errorf("invalid project name %q (use lowercase letters, digits and hyphens)", p.Name)
	}
	switch strings.ToUpper(p.Name) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return fmt.Errorf("reserved project name %q", p.Name)
	}
	return module.CheckPath(p.Module)
}

// Has reports whether a component contributes to this service.
func (p Project) Has(component string) bool { return slices.Contains(p.Components, component) }

// ProtoPackage keeps the wire contract independent of Go module paths and versions.
func (p Project) ProtoPackage() string {
	segments := strings.Split(p.Name, "-")
	for i, s := range segments {
		if s[0] >= '0' && s[0] <= '9' {
			segments[i] = "_" + s
		}
	}
	return strings.Join(segments, ".") + ".hello.v1"
}
