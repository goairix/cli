package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// Command syntax is derived from commandSpecs so help, flags, and completion stay aligned.
func commandUsage(lang locale.Language, cmd string) string {
	return lang.Text("usage: ", "用法：") + commandSpecs[cmd].usage.In(lang)
}

func isHelp(arg string) bool { return arg == "-h" || arg == "--help" }

// Recognize command help before a token can be consumed as a name or path.
// Commands with value-taking options delegate trailing help to their FlagSet.
func helpCommand(args []string) string {
	for n := min(3, len(args)-1); n > 0; n-- {
		cmd := strings.Join(args[:n], " ")
		spec, known := commandSpecs[cmd]
		if !known {
			continue
		}
		if isHelp(args[n]) {
			return cmd
		}
		if spec.trailingHelp && isHelp(args[len(args)-1]) && !slices.Contains(args[n:], "--") {
			return cmd
		}
		break
	}
	return ""
}

// Named flag sets also accept help after the positional argument.
func parseFlags(f *flag.FlagSet, args []string, lang locale.Language, out io.Writer) error {
	if lang != locale.Chinese {
		f.SetOutput(out)
		return f.Parse(args)
	}
	// The standard flag package prints English diagnostics before returning its error.
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	err := f.Parse(args)
	if err == nil {
		return nil
	}
	if errors.Is(err, flag.ErrHelp) {
		if _, writeErr := fmt.Fprintln(out, commandUsage(lang, f.Name())); writeErr != nil {
			return writeErr
		}
		var writeErr error
		f.VisitAll(func(option *flag.Flag) {
			if writeErr == nil {
				_, writeErr = fmt.Fprintf(out, "  --%s  %s\n", option.Name, option.Usage)
			}
		})
		if writeErr != nil {
			return writeErr
		}
		return err
	}
	msg := err.Error()
	for _, p := range []struct{ prefix, label string }{
		{"flag provided but not defined: ", "未知选项 "}, {"flag needs an argument: ", "选项缺少参数："},
		{"bad flag syntax: ", "选项格式错误："},
	} {
		if value, ok := strings.CutPrefix(msg, p.prefix); ok {
			return errors.New(p.label + value)
		}
	}
	var value, name string
	if _, scanErr := fmt.Sscanf(msg, "invalid boolean value %q for -%s", &value, &name); scanErr == nil {
		name = strings.TrimSuffix(name, ":")
		return fmt.Errorf("--%s 的值 %q 无效，请输入 true 或 false", name, value)
	}
	return fmt.Errorf("选项无效：%w", err)
}

// matchBoolFlag matches "--name", "--name=true", or "--name=false" (using strconv.ParseBool)
// so hand-parsed commands behave consistently with flag.FlagSet commands.
func matchBoolFlag(arg, name string) (matched bool, val bool, err error) {
	flagName := "--" + name
	if arg == flagName {
		return true, true, nil
	}
	if raw, ok := strings.CutPrefix(arg, flagName+"="); ok {
		v, perr := strconv.ParseBool(raw)
		if perr != nil {
			return true, false, locale.Errorf("invalid boolean value for %s: %q (use true or false)", "%s 的值 %q 无效，请输入 true 或 false", flagName, raw)
		}
		return true, v, nil
	}
	return false, false, nil
}

func matchYesFlag(arg string) (matched bool, val bool, err error) {
	if ok, v, ferr := matchBoolFlag(arg, "yes"); ok {
		return true, v, ferr
	}
	if arg == "-y" {
		return true, true, nil
	}
	if raw, ok := strings.CutPrefix(arg, "-y="); ok {
		v, perr := strconv.ParseBool(raw)
		if perr != nil {
			return true, false, locale.Errorf("invalid boolean value for -y: %q (use true or false)", "-y 的值 %q 无效，请输入 true 或 false", raw)
		}
		return true, v, nil
	}
	return false, false, nil
}
