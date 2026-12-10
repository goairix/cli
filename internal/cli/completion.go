package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

const completionUsage = "goairix completion <zsh|bash>"

//go:embed completion.bash
var bashCompletion string

//go:embed completion.zsh
var zshCompletion string

func printCompletionScript(lang locale.Language, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New(commandUsage(lang, "completion"))
	}
	var script string
	switch args[0] {
	case "bash":
		script = bashCompletion
	case "zsh":
		script = zshCompletion
	default:
		return errors.New(commandUsage(lang, "completion"))
	}
	_, err := io.WriteString(out, script)
	return err
}

// Derive each command level from the same paths used for command help.
func childCommands(path string) []string {
	var children []string
	if path == "" || path == "stack" {
		children = append(children, "help")
	}
	prefix := path
	if path != "" {
		prefix += " "
	}
	for cmd := range syntax {
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			child, _, _ := strings.Cut(rest, " ")
			children = append(children, child)
		}
	}
	slices.Sort(children)
	return slices.Compact(children)
}

// FlagSet accepts both dash spellings. Commands that parse an exact switch store it with two dashes.
var commandOptions = map[string][]string{
	"new":                  {"-components", "-go-module", "-dry-run"},
	"add":                  {"--dry-run"},
	"module add":           {"--dry-run"},
	"skill install":        {"-dir"},
	"stack init":           {"-go-module-prefix"},
	"stack service add":    {"-as", "-repo", "-branch", "-dry-run"},
	"stack service new":    {"-go-module", "-components", "-dir", "-repo", "-branch", "-dry-run"},
	"stack up":             {"--bootstrap"},
	"stack logs":           {"-f", "-follow", "-tail", "-since", "-timestamps"},
	"stack config publish": {"-file"},
	"stack config diff":    {"-file"},
	"stack config get":     {"-out", "-force"},
	"stack config render":  {"-out"},
}

func longOption(key string) string {
	if len(key) > 1 && key[0] == '-' && key[1] != '-' {
		return "-" + key
	}
	return key
}

// Flags on these commands follow a required service, module, or project argument.
func optionsAt(path string, positional []string, word string) []string {
	switch path {
	case "new", "module add", "stack init", "stack service new", "stack service add", "stack logs", "stack config publish", "stack config diff", "stack config get", "stack config render":
		if len(positional) == 0 {
			return nil
		}
	}
	var options []string
	short := longOption(word) != word
	for _, option := range commandOptions[path] {
		if !short {
			options = append(options, longOption(option))
		} else if !strings.HasPrefix(option, "--") {
			options = append(options, option)
		}
	}
	return options
}

type completionContext struct {
	path       string
	pending    string
	positional []string
	used       []string
}

func (c *completionContext) consume(word string) bool {
	if c.pending != "" {
		c.pending = ""
		return true
	}
	if strings.HasPrefix(word, "-") {
		key, _, inline := strings.Cut(word, "=")
		if key != "--lang" && !slices.Contains(optionsAt(c.path, c.positional, key), key) {
			return false
		}
		key = longOption(key)
		if !inline && (key == "--lang" || takesOptionValue(key)) {
			c.pending = key
		}
		c.used = append(c.used, key)
		return true
	}
	if children := childCommands(c.path); len(children) > 0 {
		if !slices.Contains(children, word) {
			return false
		}
		c.path = strings.TrimSpace(c.path + " " + word)
	} else {
		c.positional = append(c.positional, word)
	}
	return true
}

// Complete only the words up to the cursor. Path markers delegate traversal to the shell.
func writeCompletions(root string, words []string, out io.Writer) error {
	if len(words) == 0 {
		return nil
	}
	var c completionContext
	for _, word := range words[:len(words)-1] {
		if !c.consume(word) {
			return nil
		}
	}
	current := words[len(words)-1]
	options := optionsAt(c.path, c.positional, current)
	var prefix string
	if key, value, inline := strings.Cut(current, "="); c.pending == "" && inline &&
		(key == "--lang" || slices.Contains(options, key)) {
		prefix, c.pending, current = key+"=", longOption(key), value
	}
	var candidates []string
	switch {
	case c.pending != "":
		switch c.pending {
		case "--lang":
			candidates = []string{"en", "zh"}
		case "--dir":
			candidates = []string{":directories"}
		case "--file", "--out":
			candidates = []string{":files"}
		case "--components":
			parts := strings.Split(current, ",")
			last := strings.LastIndex(current, ",") + 1
			prefix += current[:last]
			current = current[last:]
			selected := parts[:len(parts)-1]
			candidates = componentChoices(selected)
			if !slices.Contains(selected, defaultComponents) {
				candidates = append(candidates, defaultComponents)
			}
		}
	case strings.HasPrefix(current, "-"):
		candidates = append([]string{"--help", "-h", "--lang"}, options...)
		candidates = slices.DeleteFunc(candidates, func(s string) bool { return slices.Contains(c.used, longOption(s)) })
	default:
		candidates = childCommands(c.path)
		switch c.path {
		case "add":
			candidates = componentChoices(c.positional)
		case "stack service add":
			if len(c.positional) == 0 {
				candidates = []string{":directories"}
			}
		case "stack dev", "stack logs", "stack config publish", "stack config diff", "stack config get", "stack config render":
			if len(c.positional) == 0 {
				candidates = serviceChoices(root, c.path)
			}
		}
		if len(candidates) == 0 && current == "" {
			for _, option := range options {
				if !slices.Contains(c.used, option) {
					candidates = append(candidates, option)
				}
			}
		}
	}

	slices.Sort(candidates)
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, ":") {
			_, err := fmt.Fprintln(out, candidate)
			return err
		}
		if strings.HasPrefix(candidate, current) {
			if _, err := fmt.Fprintln(out, prefix+candidate); err != nil {
				return err
			}
		}
	}
	return nil
}

func componentChoices(selected []string) []string {
	catalog, err := scaffold.EmbeddedCatalog()
	if err != nil {
		return nil
	}
	names := slices.AppendSeq(slices.Collect(maps.Keys(catalog.Components)), maps.Keys(catalog.Aliases))
	return slices.DeleteFunc(names, func(s string) bool { return slices.Contains(selected, s) })
}

func serviceChoices(root, path string) []string {
	m, err := stack.Load(root)
	if err != nil {
		return nil
	}
	needsConfigKey := path == "stack config publish" || path == "stack config diff" || path == "stack config get"
	var names []string
	for name, service := range m.Services {
		if !needsConfigKey || service.ConfigKey != "" {
			names = append(names, name)
		}
	}
	if g := m.Gateway; g != nil {
		if g.Mode == "managed" && (!needsConfigKey || g.ConfigFrom.Type == "etcd") {
			names = append(names, "gateway")
		} else if path == "stack config get" && g.Mode == "external" && g.ConfigFrom.Type == "etcd" {
			names = append(names, "gateway")
		}
	}
	return names
}
