package stack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// buildEnvRules also protects runtime files bound to another service in the same stack.
func buildEnvRules(root, contextDir string, services map[string]Service) ([]string, error) {
	contextInfo, err := buildDirectoryInfo(contextDir)
	if err != nil {
		return nil, err
	}
	var rules []string
	for _, alias := range keys(services) {
		name := services[alias].EnvFile
		if name == "" {
			continue
		}
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("services.%s.envFile must be in the stack directory", alias)
		}
		path, err := canonicalPath(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		rule, err := envRuleForContext(contextInfo, path)
		if err != nil {
			return nil, fmt.Errorf("services.%s.envFile: %w", alias, err)
		}
		if rule != "" && !slices.Contains(rules, rule) {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

// On Windows, Stat(path) may defer the identity lookup until SameFile, where
// a sharing error is indistinguishable from two different directories.
func buildDirectoryInfo(dir string) (os.FileInfo, error) {
	if runtime.GOOS != "windows" {
		return os.Stat(dir)
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}

func envRuleForContext(contextInfo os.FileInfo, path string) (string, error) {
	// Compare directory identities so case aliases and symlinks cannot hide an in-context file.
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := buildDirectoryInfo(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		// Walk to an existing ancestor before deciding whether a missing
		// binding belongs to this build context.
		if info != nil && os.SameFile(info, contextInfo) {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return "", err
			}
			rule := filepath.ToSlash(rel)
			// Docker matches the names in the archive, even on case-insensitive filesystems.
			for part := range strings.SplitSeq(rule, "/") {
				entries, err := os.ReadDir(dir)
				if err != nil {
					return "", err
				}
				if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == part }) {
					return "", fmt.Errorf("use the on-disk spelling of %s", path)
				}
				dir = filepath.Join(dir, part)
			}
			if strings.ContainsAny(rule, "\r\n") || rule != strings.TrimSpace(rule) {
				return "", fmt.Errorf("cannot represent %q in a Docker ignore file", rule)
			}
			return dockerIgnoreLiteral.Replace(rule), nil
		}
		if dir == filepath.Dir(dir) {
			return "", nil
		}
	}
}

var dockerIgnoreLiteral = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`, "!", `\!`, "#", `\#`,
)
