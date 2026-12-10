package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

const langEnvVar = "GOAIRIX_LANG"

// splitLanguage leaves subcommand arguments, option values and everything after -- intact.
// GOAIRIX_LANG sets the default language when --lang is not explicitly provided.
func splitLanguage(args []string) (locale.Language, []string, error) {
	lang := locale.English
	if env := strings.TrimSpace(os.Getenv(langEnvVar)); env != "" {
		switch locale.Language(env) {
		case locale.English, locale.Chinese:
			lang = locale.Language(env)
		default:
			return lang, nil, fmt.Errorf("invalid %s %q (en, zh)", langEnvVar, env)
		}
	}
	var command []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			command = append(command, args[i:]...)
			break
		}
		key, value, inline := strings.Cut(arg, "=")
		if key != "--lang" {
			command = append(command, arg)
			if !inline && i+1 < len(args) && takesOptionValue(key) {
				i++
				command = append(command, args[i])
			}
			continue
		}
		if !inline && i+1 < len(args) {
			i++
			value = args[i]
		}
		switch locale.Language(value) {
		case locale.English, locale.Chinese:
			lang = locale.Language(value)
		default:
			return lang, nil, fmt.Errorf(lang.Text("invalid --lang %q (en, zh)", "--lang 的值 %q 无效，请使用 en 或 zh"), value)
		}
	}
	return lang, command, nil
}

func takesOptionValue(key string) bool {
	name, ok := strings.CutPrefix(key, "-")
	if !ok {
		return false
	}
	switch strings.TrimPrefix(name, "-") {
	case "go-module", "go-module-prefix", "components", "as", "dir", "repo", "branch", "file", "out", "tail", "since":
		return true
	}
	return false
}
