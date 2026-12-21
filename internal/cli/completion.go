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

const completionUsage = "goairix completion <zsh|bash|powershell>"

//go:embed completion.bash
var bashCompletion string

//go:embed completion.zsh
var zshCompletion string

//go:embed completion.ps1
var powershellCompletion string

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
	case "powershell":
		script = powershellCompletion
	default:
		return errors.New(commandUsage(lang, "completion"))
	}
	_, err := io.WriteString(out, script)
	return err
}

// Derive each command level from commandSpecs.
func childCommands(path string) []string {
	var children []string
	if path == "" || path == "stack" {
		children = append(children, "help")
	}
	prefix := path
	if path != "" {
		prefix += " "
	}
	for cmd := range commandSpecs {
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			child, _, _ := strings.Cut(rest, " ")
			children = append(children, child)
		}
	}
	slices.Sort(children)
	return slices.Compact(children)
}

func longOption(key string) string {
	if len(key) > 1 && key[0] == '-' && key[1] != '-' {
		return "-" + key
	}
	return key
}

// Flags on commands marked optionsAfterPos follow a required service, module, or project argument.
func optionsAt(path string, positional []string, word string) []string {
	spec, ok := commandSpecs[path]
	if !ok {
		return nil
	}
	if spec.optionsAfterPos && len(positional) == 0 {
		return nil
	}
	var options []string
	short := longOption(word) != word
	for _, opt := range spec.options {
		option := opt.name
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
		case "--config":
			candidates = []string{":files"}
		case "--format":
			if c.path != "build" && c.path != "stack build" {
				candidates = []string{"shell", "env", "json"}
			}
		case "--tag":
			candidates = []string{"branch-sha", "date", "datetime", "datetime-sha", "git-branch", "git-sha", "git-tag", "latest", "timestamp", "timestamp-sha", "unix"}
		case "--ssh":
			candidates = []string{"default"}
		case "--platform":
			candidates = []string{"all", "amd64", "arm64", "linux/amd64", "linux/amd64,linux/arm64", "linux/arm64"}
		case "--file":
			candidates = []string{":files"}
		case "--output":
			candidates = []string{":directories"}
		case "--discovery":
			candidates = []string{"static", "registry"}
		case "--config-mode":
			candidates = []string{"local", "etcd"}
		case "--path":
			candidates = []string{":directories"}
		case "--go":
			candidates = []string{"stack", "system"}
		case "--infra":
			parts := strings.Split(current, ",")
			last := strings.LastIndex(current, ",") + 1
			prefix += current[:last]
			current = current[last:]
			selected := parts[:len(parts)-1]
			allInfra := []string{"etcd", "postgres", "mysql", "redis", "rabbitmq", "minio"}
			candidates = slices.DeleteFunc(allInfra, func(s string) bool { return slices.Contains(selected, s) })
		case "--exclude":
			parts := strings.Split(current, ",")
			last := strings.LastIndex(current, ",") + 1
			prefix += current[:last]
			current = current[last:]
			selected := parts[:len(parts)-1]
			candidates = slices.DeleteFunc(serviceChoices(root, "stack up"), func(s string) bool { return slices.Contains(selected, s) })
		case "--components":
			parts := strings.Split(current, ",")
			last := strings.LastIndex(current, ",") + 1
			prefix += current[:last]
			current = current[last:]
			selected := parts[:len(parts)-1]
			candidates = componentChoices(selected)
			if !slices.Contains(selected, "full") && !slices.Contains(selected, defaultComponents) {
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
		case "stack service remove":
			if len(c.positional) == 0 {
				candidates = serviceChoices(root, c.path)
			}
		case "stack up", "stack dash", "stack build":
			candidates = slices.DeleteFunc(serviceChoices(root, c.path), func(s string) bool { return slices.Contains(c.positional, s) })
		case "proto release":
			if len(c.positional) == 0 {
				candidates = []string{"major", "minor", "patch"}
			}
		case "stack test", "stack lint", "stack gen", "stack upgrade", "stack deps sync", "stack proto sync":
			candidates = slices.DeleteFunc(serviceChoices(root, c.path), func(s string) bool { return slices.Contains(c.positional, s) })
		case "stack restart", "stack logs", "stack env":
			if len(c.positional) == 0 {
				candidates = serviceChoices(root, c.path)
			}
		case "stack go use":
			if len(c.positional) == 0 {
				candidates = []string{"stack", "system"}
			}
		case "stack ide":
			if len(c.positional) == 0 {
				candidates = []string{"all", "goland", "vscode"}
			}
		case "stack open":
			if len(c.positional) == 0 {
				candidates = openChoices(root)
			}
		case "stack shell":
			switch len(c.positional) {
			case 0:
				candidates = shellChoices(root)
			case 1:
				if c.positional[0] == "postgres" || c.positional[0] == "mysql" {
					candidates = serviceChoices(root, c.path)
				}
			}
		case "stack link":
			if len(c.positional) < 2 {
				candidates = slices.DeleteFunc(serviceChoices(root, c.path), func(s string) bool { return slices.Contains(c.positional, s) })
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
	if slices.Contains(selected, "full") {
		return nil
	}
	catalog, err := scaffold.EmbeddedCatalog()
	if err != nil {
		return nil
	}
	names := slices.AppendSeq(slices.Collect(maps.Keys(catalog.Components)), maps.Keys(catalog.Aliases))
	return slices.DeleteFunc(names, func(s string) bool { return slices.Contains(selected, s) })
}

func openChoices(root string) []string {
	m, err := stack.Load(root)
	if err != nil {
		return []string{"etcd", "gateway", "minio", "rabbitmq"}
	}
	var names []string
	if m.GatewayEnabled() {
		names = append(names, "gateway")
	}
	if m.EtcdUIEnabled() {
		names = append(names, "etcd")
	}
	if m.RabbitMQLocal() {
		names = append(names, "rabbitmq")
	}
	if m.MinIOLocal() {
		names = append(names, "minio")
	}
	if len(names) == 0 {
		return []string{"etcd", "gateway", "minio", "rabbitmq"}
	}
	return names
}

func shellChoices(root string) []string {
	m, err := stack.Load(root)
	if err != nil {
		return []string{"mysql", "postgres", "redis"}
	}
	var names []string
	if m.PostgresEnabled() {
		names = append(names, "postgres")
	}
	if m.MySQLEnabled() {
		names = append(names, "mysql")
	}
	if m.RedisEnabled() {
		names = append(names, "redis")
	}
	if len(names) == 0 {
		return []string{"mysql", "postgres", "redis"}
	}
	return names
}

func serviceChoices(root, path string) []string {
	m, err := stack.Load(root)
	if err != nil {
		return nil
	}
	var names []string
	for name := range m.Services {
		names = append(names, name)
	}
	if path != "stack service remove" && path != "stack test" && path != "stack lint" && path != "stack gen" && path != "stack upgrade" && path != "stack deps sync" && path != "stack proto sync" && path != "stack shell" && path != "stack link" && m.GatewayEnabled() {
		names = append(names, "gateway")
	}
	if path == "stack logs" {
		if m.EtcdEnabled() {
			names = append(names, "etcd")
			if m.EtcdUIEnabled() {
				names = append(names, "etcd-manager")
			}
		}
		if m.PostgresLocal() {
			names = append(names, "postgres")
		}
		if m.MySQLLocal() {
			names = append(names, "mysql")
		}
		if m.RedisLocal() {
			names = append(names, "redis")
		}
		if m.RabbitMQLocal() {
			names = append(names, "rabbitmq")
		}
		if m.MinIOLocal() {
			names = append(names, "minio")
		}
	}
	return names
}
