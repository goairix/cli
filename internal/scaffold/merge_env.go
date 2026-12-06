package scaffold

import (
	"cmp"
	"regexp"
	"strings"
)

const envKey = `[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)[ \t]*=`

// Commented examples reserve their key too. Consume quoted active values so a
// line inside a multiline value cannot be mistaken for another declaration.
var envEntry = regexp.MustCompile(`(?m)^[ \t]*#` + envKey + `|^` + envKey +
	`[ \t]*(?:"(?:[^"\\]|\\[\s\S])*"|'(?:[^'\\]|\\[\s\S])*')?`)

// addEnvExamples appends missing settings without rewriting a customized file.
// A template edit other than inserting assignments still needs a three-way merge.
func addEnvExamples(base, local, target []byte) ([]byte, bool) {
	existing := map[string]bool{}
	for _, match := range envEntry.FindAllStringSubmatch(string(local), -1) {
		existing[cmp.Or(match[1], match[2])] = true
	}
	remaining := string(base)
	var additions []string
	for line := range strings.Lines(string(target)) {
		if rest, ok := strings.CutPrefix(remaining, line); ok {
			remaining = rest
			continue
		}
		match := envEntry.FindStringSubmatch(line)
		if match == nil {
			return nil, false
		}
		key := cmp.Or(match[1], match[2])
		if !existing[key] {
			additions = append(additions, strings.TrimRight(line, "\r\n"))
			existing[key] = true
		}
	}
	if remaining != "" {
		return nil, false
	}
	if len(additions) == 0 {
		return local, true
	}
	ending := "\n"
	content := string(local)
	if strings.Contains(content, "\r\n") {
		ending = "\r\n"
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += ending
	}
	return []byte(content + strings.Join(additions, ending) + ending), true
}
