package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// Command syntax is shared by explicit help and invalid invocations.
var syntax = map[string]locale.Message{
	"completion":           {En: completionUsage, Zh: "goairix completion <zsh|bash>"},
	"completion bash":      {En: "goairix completion bash", Zh: "goairix completion bash"},
	"completion zsh":       {En: "goairix completion zsh", Zh: "goairix completion zsh"},
	"new":                  {En: "goairix new <name> --go-module <path> [--components <list>] [--dry-run] (default components: base)", Zh: "goairix new <名称> [--go-module <模块路径>] [--components <组件列表>] [--dry-run]（默认组件：base）"},
	"add":                  {En: "goairix add <component...> [--dry-run]", Zh: "goairix add <组件...> [--dry-run]"},
	"module":               {En: moduleUsage, Zh: "goairix module add <名称> [--dry-run]"},
	"module add":           {En: moduleUsage, Zh: "goairix module add <名称> [--dry-run]"},
	"skill":                {En: skillUsage, Zh: "goairix skill install [--dir <项目目录>]"},
	"skill install":        {En: skillUsage, Zh: "goairix skill install [--dir <项目目录>]"},
	"version":              {En: "goairix version", Zh: "goairix version"},
	"stack init":           {En: "goairix stack init <name> [--go-module-prefix <prefix>]", Zh: "goairix stack init <名称> [--go-module-prefix <前缀>]"},
	"stack service":        {En: "goairix stack service add <path> [--as alias] | new <name> [--go-module <module>] [--components <list>] [--dir path] [--dry-run]", Zh: "goairix stack service add <路径> 或 goairix stack service new <名称>，使用 --help 查看选项"},
	"stack service add":    {En: "goairix stack service add <path> [--as alias] [--repo <url> --branch <branch>] [--dry-run]", Zh: "goairix stack service add <路径> [--as <别名>] [--repo <仓库地址> --branch <分支>] [--dry-run]"},
	"stack service new":    {En: "goairix stack service new <name> [--go-module <module>] [--components <list>] [--dir path] [--repo <url> --branch <branch>] [--dry-run] (default components: base)", Zh: "goairix stack service new <名称> [--go-module <模块路径>] [--components <组件列表>] [--dir <目录>] [--repo <仓库地址> --branch <分支>] [--dry-run]（默认组件：base）"},
	"stack config":         {En: "goairix stack config render|get|diff|publish <alias|gateway> ...", Zh: "goairix stack config render|get|diff|publish <服务别名|gateway> ..."},
	"stack config publish": {En: "goairix stack config publish <alias|gateway> --file <yaml>", Zh: "goairix stack config publish <服务别名|gateway> --file <配置文件>"},
	"stack config diff":    {En: "goairix stack config diff <alias|gateway> --file <yaml>", Zh: "goairix stack config diff <服务别名|gateway> --file <配置文件>"},
	"stack config get":     {En: "goairix stack config get <alias|gateway> [--out <file>] [--force]", Zh: "goairix stack config get <服务别名|gateway> [--out <输出文件>] [--force]"},
	"stack config render":  {En: "goairix stack config render <alias|gateway> --out <new-file>", Zh: "goairix stack config render <服务别名|gateway> --out <新文件>"},
	"stack dev":            {En: "goairix stack dev <alias>", Zh: "goairix stack dev <服务别名>"},
	"stack logs":           {En: "goairix stack logs <target> [-f|--follow] [--tail <n>] [--since <duration>] [--timestamps]", Zh: "goairix stack logs <目标> [-f|--follow] [--tail <行数>] [--since <时长>] [--timestamps]"},
	"stack up":             {En: "goairix stack up [--bootstrap]", Zh: "goairix stack up [--bootstrap]"},
	"stack down":           {En: "goairix stack down", Zh: "goairix stack down"},
	"stack status":         {En: "goairix stack status", Zh: "goairix stack status"},
	"stack plan":           {En: "goairix stack plan", Zh: "goairix stack plan"},
}

func commandUsage(lang locale.Language, cmd string) string {
	return lang.Text("usage: ", "用法：") + syntax[cmd].In(lang)
}

func isHelp(arg string) bool { return arg == "-h" || arg == "--help" }

// Recognize command help before a token can be consumed as a name or path.
// Commands with value-taking options delegate trailing help to their FlagSet.
func helpCommand(args []string) string {
	for n := min(3, len(args)-1); n > 0; n-- {
		cmd := strings.Join(args[:n], " ")
		if _, known := syntax[cmd]; !known {
			continue
		}
		if isHelp(args[n]) {
			return cmd
		}
		switch cmd {
		case "add", "module add", "stack up", "stack dev":
			if isHelp(args[len(args)-1]) && !slices.Contains(args[n:], "--") {
				return cmd
			}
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
