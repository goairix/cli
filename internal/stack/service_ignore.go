package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ignoreNewService appends an anchored directory rule. Preview and recovery use the same checks.
func ignoreNewService(stack *os.Root, path string, write bool) error {
	if !filepath.IsLocal(path) {
		return nil
	}
	if strings.ContainsAny(path, "\r\n") {
		return fmt.Errorf("cannot represent service path %q in .gitignore", path)
	}
	pattern := "/" + gitIgnoreLiteral.Replace(filepath.ToSlash(path)) + "/"
	const name = ".gitignore"
	var original []byte
	mode := fs.FileMode(0644)
	info, err := stack.Lstat(name)
	if err == nil {
		original, err = regularFile(stack, name)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !write {
		return nil
	}
	// A later negation may override an existing rule; put the directory last in that case.
	ignored := false
	for line := range strings.SplitSeq(string(original), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == pattern {
			ignored = true
		} else if strings.HasPrefix(line, "!") {
			ignored = false
		}
	}
	if ignored {
		return nil
	}
	eol := "\n"
	if bytes.Contains(original, []byte("\r\n")) {
		eol = "\r\n"
	}
	addition := pattern + eol
	if len(original) > 0 && original[len(original)-1] != '\n' {
		addition = eol + addition
	}
	return replaceFile(stack, name, original, append(bytes.Clone(original), addition...), mode)
}

var gitIgnoreLiteral = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)
