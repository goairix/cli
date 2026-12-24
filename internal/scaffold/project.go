// Package scaffold creates and extends projects using their locked template packs.
package scaffold

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/module"

	"github.com/goairix/cli/internal/locale"
)

// Version identifies the CLI that writes a new project record.
const Version = "v1.3.4"

// Project management modes stored in .goairix.yaml.
const (
	ModeManaged = "managed"
	ModeAdopted = "adopted"
)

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
	Mode          string       `yaml:"mode,omitempty"`
	Name          string       `yaml:"name"`
	Module        string       `yaml:"module"`
	Components    []string     `yaml:"components"`
	Template      TemplateLock `yaml:"template,omitempty"`
	Database      string       `yaml:"-"` // optional initial database.database override for configs/config.yaml
}

// EffectiveMode returns "adopted" for adopted legacy/existing services and "managed" otherwise.
func (p Project) EffectiveMode() string {
	if strings.TrimSpace(p.Mode) == ModeAdopted {
		return ModeAdopted
	}
	return ModeManaged
}

// IsAdopted reports whether this service was onboarded via `goairix adopt` without a template lock.
func (p Project) IsAdopted() bool {
	return p.EffectiveMode() == ModeAdopted
}

var validName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// Validate checks user-controlled directory and Go module names before filesystem access.
func (p Project) Validate() error {
	if len(p.Name) > 100 || !validName.MatchString(p.Name) || !filepath.IsLocal(p.Name) {
		return locale.Errorf("invalid project name %q (use lowercase letters, digits and hyphens)", "项目名 %q 无效，请使用小写字母、数字和连字符", p.Name)
	}
	switch strings.ToUpper(p.Name) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return locale.Errorf("reserved project name %q", "%q 是保留的项目名", p.Name)
	}
	if err := module.CheckPath(p.Module); err != nil {
		return locale.Errorf("%w", "Go 模块路径无效：%w", err)
	}
	return nil
}

// Has reports whether a component contributes to this service.
func (p Project) Has(component string) bool { return slices.Contains(p.Components, component) }

// DatabaseName returns the default SQL database name derived from the project name,
// or the explicit initial override when provided.
func (p Project) DatabaseName() string {
	if db := strings.TrimSpace(p.Database); db != "" {
		return db
	}
	return strings.ReplaceAll(p.Name, "-", "_")
}

// APIModule names the independently versioned contract in the repository's api directory.
func (p Project) APIModule() string {
	root, _, _ := module.SplitPathVersion(p.Module)
	// gopkg.in requires a terminal .vN, so publish its submodule at the backing repository.
	if repo, ok := strings.CutPrefix(root, "gopkg.in/"); ok {
		if !strings.Contains(repo, "/") {
			repo = "go-" + repo + "/" + repo
		}
		root = "github.com/" + repo
	}
	return root + "/api"
}

var protoIdentifier = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// ProtoNamespace preserves the contract's module identity in linked Protobuf symbols.
func (p Project) ProtoNamespace() string {
	parts := strings.Split(strings.TrimSuffix(p.APIModule(), "/api"), "/")
	for i, part := range parts {
		separator := "-"
		if i == 0 {
			separator = "."
		}
		name := strings.ReplaceAll(part, separator, "_")
		// Reserve x_ for lossless encoding of unusual module path segments.
		if strings.Contains(part, "_") || strings.HasPrefix(name, "x_") || !protoIdentifier.MatchString(name) {
			name = "x_" + hex.EncodeToString([]byte(part))
		}
		parts[i] = name
	}
	return strings.Join(parts, ".")
}

// ProtoFilePrefix keeps descriptor paths distinct without exceeding filename length limits.
func (p Project) ProtoFilePrefix() string {
	parts := strings.Split(p.ProtoNamespace(), ".")
	name := parts[len(parts)-1]
	if len(name) > 48 {
		name = strings.TrimRight(name[:48], "_")
	}
	digest := sha256.Sum256([]byte(p.APIModule()))
	return name + "_" + hex.EncodeToString(digest[:12])
}

// ProtoPackage keeps the wire names used by earlier template packs.
func (p Project) ProtoPackage() string {
	segments := strings.Split(p.Name, "-")
	for i, s := range segments {
		if s[0] >= '0' && s[0] <= '9' {
			segments[i] = "_" + s
		}
	}
	return strings.Join(segments, ".") + ".hello.v1"
}
