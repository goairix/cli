package cli

import (
	"strings"

	"github.com/goairix/cli/internal/locale"
)

type optionSpec struct {
	name     string // Single-dash form accepts -x and --x (FlagSet); double-dash form requires --x.
	takesVal bool
}

type commandSpec struct {
	usage           locale.Message
	options         []optionSpec
	optionsAfterPos bool
	trailingHelp    bool
}

// commandSpecs is the single source of truth for help syntax, option metadata,
// --lang scanning (takesOptionValue), and shell tab completion.
var commandSpecs = map[string]commandSpec{
	"completion": {
		usage: locale.Message{En: completionUsage, Zh: "goairix completion <zsh|bash|powershell>"},
	},
	"completion bash": {
		usage: locale.Message{En: "goairix completion bash", Zh: "goairix completion bash"},
	},
	"completion zsh": {
		usage: locale.Message{En: "goairix completion zsh", Zh: "goairix completion zsh"},
	},
	"completion powershell": {
		usage: locale.Message{En: "goairix completion powershell", Zh: "goairix completion powershell"},
	},
	"new": {
		usage:           locale.Message{En: "goairix new <name> --go-module <path> [--components <list>] [--dry-run] (default components: base; full selects all)", Zh: "goairix new <名称> [--go-module <模块路径>] [--components <组件列表>] [--dry-run]（默认组件：base，full 表示全量组件）"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-components", takesVal: true},
			{name: "-go-module", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"add": {
		usage:        locale.Message{En: "goairix add <component...> [--dry-run]", Zh: "goairix add <组件...> [--dry-run]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
		},
	},
	"module": {
		usage: locale.Message{En: moduleUsage, Zh: "goairix module add <名称> [--dry-run]"},
	},
	"module add": {
		usage:           locale.Message{En: moduleUsage, Zh: "goairix module add <名称> [--dry-run]"},
		optionsAfterPos: true,
		trailingHelp:    true,
		options: []optionSpec{
			{name: "--dry-run"},
		},
	},
	"skill": {
		usage: locale.Message{En: skillUsage, Zh: "goairix skill install [--dir <项目目录>]"},
	},
	"skill install": {
		usage: locale.Message{En: skillUsage, Zh: "goairix skill install [--dir <项目目录>]"},
		options: []optionSpec{
			{name: "-dir", takesVal: true},
		},
	},
	"version": {
		usage:        locale.Message{En: "goairix version [--json]", Zh: "goairix version [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack init": {
		usage:           locale.Message{En: "goairix stack init <name> [--go-module-prefix <prefix>]", Zh: "goairix stack init <名称> [--go-module-prefix <前缀>]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-go-module-prefix", takesVal: true},
		},
	},
	"stack service": {
		usage: locale.Message{En: "goairix stack service add <path> [--as alias] | new <name> [--go-module <module>] [--components <list>] [--dir path] [--dry-run]", Zh: "goairix stack service add <路径> 或 goairix stack service new <名称>，使用 --help 查看选项"},
	},
	"stack service add": {
		usage:           locale.Message{En: "goairix stack service add <path> [--as alias] [--repo <url> --branch <branch>] [--dry-run]", Zh: "goairix stack service add <路径> [--as <别名>] [--repo <仓库地址> --branch <分支>] [--dry-run]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-as", takesVal: true},
			{name: "-repo", takesVal: true},
			{name: "-branch", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"stack service new": {
		usage:           locale.Message{En: "goairix stack service new <name> [--go-module <module>] [--components <list>] [--dir path] [--repo <url> --branch <branch>] [--dry-run] (default components: base; full selects all)", Zh: "goairix stack service new <名称> [--go-module <模块路径>] [--components <组件列表>] [--dir <目录>] [--repo <仓库地址> --branch <分支>] [--dry-run]（默认组件：base，full 表示全量组件）"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-go-module", takesVal: true},
			{name: "-components", takesVal: true},
			{name: "-dir", takesVal: true},
			{name: "-repo", takesVal: true},
			{name: "-branch", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"stack config": {
		usage: locale.Message{En: "goairix stack config render|get|diff|publish <alias|gateway> ...", Zh: "goairix stack config render|get|diff|publish <服务别名|gateway> ..."},
	},
	"stack config publish": {
		usage:           locale.Message{En: "goairix stack config publish <alias|gateway> --file <yaml>", Zh: "goairix stack config publish <服务别名|gateway> --file <配置文件>"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-file", takesVal: true},
		},
	},
	"stack config diff": {
		usage:           locale.Message{En: "goairix stack config diff <alias|gateway> --file <yaml>", Zh: "goairix stack config diff <服务别名|gateway> --file <配置文件>"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-file", takesVal: true},
		},
	},
	"stack config get": {
		usage:           locale.Message{En: "goairix stack config get <alias|gateway> [--out <file>] [--force]", Zh: "goairix stack config get <服务别名|gateway> [--out <输出文件>] [--force]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-out", takesVal: true},
			{name: "-force"},
		},
	},
	"stack config render": {
		usage:           locale.Message{En: "goairix stack config render <alias|gateway> --out <new-file>", Zh: "goairix stack config render <服务别名|gateway> --out <新文件>"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-out", takesVal: true},
		},
	},
	"stack dev": {
		usage:        locale.Message{En: "goairix stack dev <alias>", Zh: "goairix stack dev <服务别名>"},
		trailingHelp: true,
	},
	"stack logs": {
		usage:           locale.Message{En: "goairix stack logs <target> [-f|--follow] [--tail <n>] [--since <duration>] [--timestamps]", Zh: "goairix stack logs <目标> [-f|--follow] [--tail <行数>] [--since <时长>] [--timestamps]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-f"},
			{name: "-follow"},
			{name: "-tail", takesVal: true},
			{name: "-since", takesVal: true},
			{name: "-timestamps"},
		},
	},
	"stack up": {
		usage:        locale.Message{En: "goairix stack up [--bootstrap]", Zh: "goairix stack up [--bootstrap]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--bootstrap"},
		},
	},
	"stack down": {
		usage: locale.Message{En: "goairix stack down", Zh: "goairix stack down"},
	},
	"stack status": {
		usage:        locale.Message{En: "goairix stack status [--json]", Zh: "goairix stack status [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack plan": {
		usage:        locale.Message{En: "goairix stack plan [--json]", Zh: "goairix stack plan [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
}

var valueOptions = func() map[string]bool {
	m := map[string]bool{}
	for _, spec := range commandSpecs {
		for _, opt := range spec.options {
			if opt.takesVal {
				m[strings.TrimLeft(opt.name, "-")] = true
			}
		}
	}
	return m
}()
