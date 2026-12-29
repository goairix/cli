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
		usage:           locale.Message{En: "goairix new <name> --go-module <path> [--components <list>] [--database <name>] [--dry-run] (default components: base; full selects all)", Zh: "goairix new <名称> [--go-module <模块路径>] [--components <组件列表>] [--database <数据库名>] [--dry-run]（默认组件：base，full 表示全量组件）"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-components", takesVal: true},
			{name: "-database", takesVal: true},
			{name: "-go-module", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"adopt": {
		usage:        locale.Message{En: "goairix adopt [--name <name>] [--components <list>] [--skill] [--force] [--dry-run] [--json]", Zh: "goairix adopt [--name <名称>] [--components <组件列表>] [--skill] [--force] [--dry-run] [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-name", takesVal: true},
			{name: "-components", takesVal: true},
			{name: "--skill"},
			{name: "--force"},
			{name: "--dry-run"},
			{name: "--json"},
		},
	},
	"add": {
		usage:        locale.Message{En: "goairix add <component...> [--dry-run]", Zh: "goairix add <组件...> [--dry-run]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
		},
	},
	"upgrade": {
		usage:        locale.Message{En: "goairix upgrade [--dry-run] [--yes|-y]", Zh: "goairix upgrade [--dry-run] [--yes|-y]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--yes"},
			{name: "-y"},
		},
	},
	"module": {
		usage: locale.Message{En: moduleUsage, Zh: "goairix module add <名称> [--dry-run] [--no-wire] [--with-repo]"},
	},
	"module add": {
		usage:           locale.Message{En: moduleUsage, Zh: "goairix module add <名称> [--dry-run] [--no-wire] [--with-repo]"},
		optionsAfterPos: true,
		trailingHelp:    true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--no-wire"},
			{name: "--with-repo"},
		},
	},
	"proto": {
		usage: locale.Message{En: "goairix proto new <name> [--dry-run] [--no-gen] | status [--json] | release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]", Zh: "goairix proto new <名称> [--dry-run] [--no-gen] | status [--json] | release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]"},
	},
	"proto new": {
		usage:           locale.Message{En: protoUsage, Zh: "goairix proto new <名称> [--dry-run] [--no-gen]"},
		optionsAfterPos: true,
		trailingHelp:    true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--no-gen"},
		},
	},
	"proto status": {
		usage:        locale.Message{En: "goairix proto status [--json]", Zh: "goairix proto status [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"proto release": {
		usage:        locale.Message{En: "goairix proto release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]", Zh: "goairix proto release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--skip-breaking"},
		},
	},
	"dev": {
		usage:        locale.Message{En: "goairix dev [--config <path>] [--no-watch]", Zh: "goairix dev [--config <配置文件>] [--no-watch]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-config", takesVal: true},
			{name: "-no-watch"},
		},
	},
	"build": {
		usage:        locale.Message{En: "goairix build [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--image <ref>] [--file <path>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--build-arg K=V] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--no-cache] [--dry-run] [--json]", Zh: "goairix build [--tag <标签>] [--platform <架构列表>] [--registry <仓库前缀>] [--format <命名格式>] [--image <镜像名>] [--file <Dockerfile>] [--builder-image <构建基础镜像>] [--runtime-image <运行基础镜像>] [--alpine-mirror <镜像源>] [--build-arg K=V] [--secret <密钥>] [--ssh <SSH代理>] [--push] [--output <导出目录>] [--no-cache] [--dry-run] [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-tag", takesVal: true},
			{name: "-platform", takesVal: true},
			{name: "-registry", takesVal: true},
			{name: "-format", takesVal: true},
			{name: "-image", takesVal: true},
			{name: "-file", takesVal: true},
			{name: "-builder-image", takesVal: true},
			{name: "-runtime-image", takesVal: true},
			{name: "-alpine-mirror", takesVal: true},
			{name: "-build-arg", takesVal: true},
			{name: "-secret", takesVal: true},
			{name: "-ssh", takesVal: true},
			{name: "--push"},
			{name: "-output", takesVal: true},
			{name: "--no-cache"},
			{name: "--dry-run"},
			{name: "--json"},
		},
	},
	"gen": {
		usage:        locale.Message{En: "goairix gen", Zh: "goairix gen"},
		trailingHelp: true,
	},
	"check": {
		usage:        locale.Message{En: "goairix check [--staged] [--json]", Zh: "goairix check [--staged] [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--staged"},
			{name: "--json"},
		},
	},
	"doctor": {
		usage:        locale.Message{En: "goairix doctor [--json]", Zh: "goairix doctor [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"context": {
		usage:        locale.Message{En: "goairix context [--json]", Zh: "goairix context [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"skill": {
		usage: locale.Message{En: skillUsage, Zh: "goairix skill install [--dir <项目目录>] [--update]"},
	},
	"skill install": {
		usage: locale.Message{En: skillUsage, Zh: "goairix skill install [--dir <项目目录>] [--update]"},
		options: []optionSpec{
			{name: "-dir", takesVal: true},
			{name: "-update"},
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
		usage:           locale.Message{En: "goairix stack init <name> [--go-version <ver>] [--go <stack|system|path>] [--go-module-prefix <prefix>] [--go-proxy <goproxy>] [--infra <list>] [--database <name>]", Zh: "goairix stack init <名称> [--go-version <版本>] [--go <stack|system|路径>] [--go-module-prefix <前缀>] [--go-proxy <GOPROXY>] [--infra <中间件列表>] [--database <共享库名>]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-go-version", takesVal: true},
			{name: "-go", takesVal: true},
			{name: "-go-module-prefix", takesVal: true},
			{name: "-go-proxy", takesVal: true},
			{name: "-infra", takesVal: true},
			{name: "-database", takesVal: true},
		},
	},
	"stack service": {
		usage: locale.Message{En: "goairix stack service add <path> [--as alias] | new <name> [...] | remove <alias>", Zh: "goairix stack service add <路径> | new <名称> | remove <别名>，使用 --help 查看选项"},
	},
	"stack service add": {
		usage:           locale.Message{En: "goairix stack service add <path> [--as alias] [--database <name>] [--repo <url> --branch <branch>] [--dry-run]", Zh: "goairix stack service add <路径> [--as <别名>] [--database <数据库名>] [--repo <仓库地址> --branch <分支>] [--dry-run]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-as", takesVal: true},
			{name: "-database", takesVal: true},
			{name: "-repo", takesVal: true},
			{name: "-branch", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"stack service new": {
		usage:           locale.Message{En: "goairix stack service new <name> [--go-module <module>] [--components <list>] [--database <name>] [--dir path] [--repo <url> --branch <branch>] [--dry-run] (default components: base; full selects all)", Zh: "goairix stack service new <名称> [--go-module <模块路径>] [--components <组件列表>] [--database <数据库名>] [--dir <目录>] [--repo <仓库地址> --branch <分支>] [--dry-run]（默认组件：base，full 表示全量组件）"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-go-module", takesVal: true},
			{name: "-components", takesVal: true},
			{name: "-database", takesVal: true},
			{name: "-dir", takesVal: true},
			{name: "-repo", takesVal: true},
			{name: "-branch", takesVal: true},
			{name: "-dry-run"},
		},
	},
	"stack service remove": {
		usage:        locale.Message{En: "goairix stack service remove <alias>", Zh: "goairix stack service remove <服务别名>"},
		trailingHelp: true,
	},
	"stack gateway": {
		usage: locale.Message{En: "goairix stack gateway add [...] | remove", Zh: "goairix stack gateway add [...] | remove，使用 --help 查看选项"},
	},
	"stack gateway add": {
		usage:        locale.Message{En: "goairix stack gateway add [--path ./gateway] [--listen 127.0.0.1:8080] [--route-prefix /v1] [--discovery static|registry] [--config-mode local|etcd] [--repo <url> --branch <branch>]", Zh: "goairix stack gateway add [--path ./gateway] [--listen 127.0.0.1:8080] [--route-prefix /v1] [--discovery static|registry] [--config-mode local|etcd] [--repo <仓库地址> --branch <分支>]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-path", takesVal: true},
			{name: "-listen", takesVal: true},
			{name: "-route-prefix", takesVal: true},
			{name: "-discovery", takesVal: true},
			{name: "-config-mode", takesVal: true},
			{name: "-repo", takesVal: true},
			{name: "-branch", takesVal: true},
		},
	},
	"stack gateway remove": {
		usage:        locale.Message{En: "goairix stack gateway remove", Zh: "goairix stack gateway remove"},
		trailingHelp: true,
	},
	"stack sync": {
		usage:        locale.Message{En: "goairix stack sync [--no-go]", Zh: "goairix stack sync [--no-go]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--no-go"},
		},
	},
	"stack up": {
		usage:        locale.Message{En: "goairix stack up [alias...] [--exclude <alias,...>] [--watch]", Zh: "goairix stack up [服务别名...] [--exclude <服务别名,...>] [--watch]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-exclude", takesVal: true},
			{name: "-watch"},
		},
	},
	"stack down": {
		usage:        locale.Message{En: "goairix stack down [--clean]", Zh: "goairix stack down [--clean]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-clean"},
		},
	},
	"stack restart": {
		usage:        locale.Message{En: "goairix stack restart <alias|gateway>", Zh: "goairix stack restart <服务别名|gateway>"},
		trailingHelp: true,
	},
	"stack logs": {
		usage:        locale.Message{En: "goairix stack logs [target] [-f|--follow] [--tail <n>] [--since <duration>] [--timestamps]", Zh: "goairix stack logs [目标] [-f|--follow] [--tail <行数>] [--since <时长>] [--timestamps]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-f"},
			{name: "-follow"},
			{name: "-tail", takesVal: true},
			{name: "-since", takesVal: true},
			{name: "-timestamps"},
		},
	},
	"stack status": {
		usage:        locale.Message{En: "goairix stack status [--json]", Zh: "goairix stack status [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack env": {
		usage:           locale.Message{En: "goairix stack env <alias|gateway> [--format shell|env|json]", Zh: "goairix stack env <服务别名|gateway> [--format shell|env|json]"},
		optionsAfterPos: true,
		options: []optionSpec{
			{name: "-format", takesVal: true},
		},
	},
	"stack build": {
		usage:        locale.Message{En: "goairix stack build [alias...] [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--image <ref>] [--file <path>] [--builder-image <img>] [--runtime-image <img>] [--alpine-mirror <host>] [--build-arg K=V] [--secret <spec>] [--ssh <spec>] [--push] [--output <dir>] [--no-cache] [--dry-run] [--json]", Zh: "goairix stack build [服务别名...] [--tag <标签>] [--platform <架构列表>] [--registry <仓库前缀>] [--format <命名格式>] [--image <镜像名>] [--file <Dockerfile>] [--builder-image <构建基础镜像>] [--runtime-image <运行基础镜像>] [--alpine-mirror <镜像源>] [--build-arg K=V] [--secret <密钥>] [--ssh <SSH代理>] [--push] [--output <导出目录>] [--no-cache] [--dry-run] [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-tag", takesVal: true},
			{name: "-platform", takesVal: true},
			{name: "-registry", takesVal: true},
			{name: "-format", takesVal: true},
			{name: "-image", takesVal: true},
			{name: "-file", takesVal: true},
			{name: "-builder-image", takesVal: true},
			{name: "-runtime-image", takesVal: true},
			{name: "-alpine-mirror", takesVal: true},
			{name: "-build-arg", takesVal: true},
			{name: "-secret", takesVal: true},
			{name: "-ssh", takesVal: true},
			{name: "--push"},
			{name: "-output", takesVal: true},
			{name: "--no-cache"},
			{name: "--dry-run"},
			{name: "--json"},
		},
	},
	"stack test": {
		usage:        locale.Message{En: "goairix stack test [alias...]", Zh: "goairix stack test [服务别名...]"},
		trailingHelp: true,
	},
	"stack lint": {
		usage:        locale.Message{En: "goairix stack lint [alias...]", Zh: "goairix stack lint [服务别名...]"},
		trailingHelp: true,
	},
	"stack gen": {
		usage:        locale.Message{En: "goairix stack gen [alias...]", Zh: "goairix stack gen [服务别名...]"},
		trailingHelp: true,
	},
	"stack go": {
		usage: locale.Message{En: "goairix stack go [status [--json] | list [--json] | use <version|stack|system|path> | install [version] | env [--format shell|env|json] | clean [--all]]", Zh: "goairix stack go [status [--json] | list [--json] | use <版本|stack|system|路径> | install [版本] | env [--format shell|env|json] | clean [--all]]"},
	},
	"stack go status": {
		usage:        locale.Message{En: "goairix stack go status [--json]", Zh: "goairix stack go status [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack go list": {
		usage:        locale.Message{En: "goairix stack go list [--json]", Zh: "goairix stack go list [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack go use": {
		usage:        locale.Message{En: "goairix stack go use <version|stack|system|path>", Zh: "goairix stack go use <版本号|stack|system|路径>"},
		trailingHelp: true,
	},
	"stack go install": {
		usage:        locale.Message{En: "goairix stack go install [version]", Zh: "goairix stack go install [版本号]"},
		trailingHelp: true,
	},
	"stack go env": {
		usage:        locale.Message{En: "goairix stack go env [--format shell|env|json]", Zh: "goairix stack go env [--format shell|env|json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-format", takesVal: true},
		},
	},
	"stack go clean": {
		usage:        locale.Message{En: "goairix stack go clean [--all]", Zh: "goairix stack go clean [--all]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--all"},
		},
	},
	"stack check": {
		usage:        locale.Message{En: "goairix stack check [--json]", Zh: "goairix stack check [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack ide": {
		usage:        locale.Message{En: "goairix stack ide <vscode|goland|all> [--open]", Zh: "goairix stack ide <vscode|goland|all> [--open]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--open"},
		},
	},
	"stack open": {
		usage:        locale.Message{En: "goairix stack open [gateway|etcd|rabbitmq|minio] [--no-browser]", Zh: "goairix stack open [gateway|etcd|rabbitmq|minio] [--no-browser]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--no-browser"},
		},
	},
	"stack shell": {
		usage:        locale.Message{En: "goairix stack shell <postgres|mysql|redis> [service-alias]", Zh: "goairix stack shell <postgres|mysql|redis> [服务别名]"},
		trailingHelp: true,
	},
	"stack routes": {
		usage:        locale.Message{En: "goairix stack routes [--json]", Zh: "goairix stack routes [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack context": {
		usage:        locale.Message{En: "goairix stack context [--json]", Zh: "goairix stack context [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack dash": {
		usage:        locale.Message{En: "goairix stack dash [alias...] [--tail <n>]", Zh: "goairix stack dash [服务别名...] [--tail <行数>]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-tail", takesVal: true},
		},
	},
	"stack web": {
		usage:        locale.Message{En: "goairix stack web [--listen <addr>] [--no-browser]", Zh: "goairix stack web [--listen <地址>] [--no-browser]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "-listen", takesVal: true},
			{name: "-no-browser"},
		},
	},
	"stack upgrade": {
		usage:        locale.Message{En: "goairix stack upgrade [--dry-run] [--yes|-y] [alias|gateway...]", Zh: "goairix stack upgrade [--dry-run] [--yes|-y] [服务别名|gateway...]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--yes"},
			{name: "-y"},
		},
	},
	"stack deps": {
		usage: locale.Message{En: "goairix stack deps sync [--dry-run] [--no-tidy] [alias...]", Zh: "goairix stack deps sync [--dry-run] [--no-tidy] [服务别名...]"},
	},
	"stack deps sync": {
		usage:        locale.Message{En: "goairix stack deps sync [--dry-run] [--no-tidy] [alias...]", Zh: "goairix stack deps sync [--dry-run] [--no-tidy] [服务别名...]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
			{name: "--no-tidy"},
		},
	},
	"stack link": {
		usage:        locale.Message{En: "goairix stack link [<caller> <peer>] [--unlink] [--static] [--no-manifest] [--no-tidy]", Zh: "goairix stack link [<调用方> <目标服务>] [--unlink] [--static] [--no-manifest] [--no-tidy]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--unlink"},
			{name: "--static"},
			{name: "--no-manifest"},
			{name: "--no-tidy"},
		},
	},
	"stack proto": {
		usage: locale.Message{En: "goairix stack proto status [--json] | sync [peer...] [--dry-run]", Zh: "goairix stack proto status [--json] | sync [目标服务...] [--dry-run]"},
	},
	"stack proto status": {
		usage:        locale.Message{En: "goairix stack proto status [--json]", Zh: "goairix stack proto status [--json]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--json"},
		},
	},
	"stack proto sync": {
		usage:        locale.Message{En: "goairix stack proto sync [peer...] [--dry-run]", Zh: "goairix stack proto sync [目标服务...] [--dry-run]"},
		trailingHelp: true,
		options: []optionSpec{
			{name: "--dry-run"},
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
