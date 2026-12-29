// Package cli handles the interactive and scripted goairix commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/goairix/cli/internal/check"
	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

const helpZH = `用法：goairix [--lang=zh] <命令>
  new <名称>         创建服务并选择组件
  adopt [--dry-run]  纳管已有的 Goairix 风格存量服务并生成 .goairix.yaml（mode: adopted）
  add <组件...>      为已有服务追加组件
  upgrade [--dry-run] 将已有服务的框架层与规范文件安全升级到最新模板
  module add <名称>  添加 DDD 业务模块（自动注册 DI 与仓储层）
  proto new|status|release  创建、查看或发布符合规范的 gRPC Proto 契约
  dev                本机热重载运行当前服务
  build              构建当前服务的 Docker / OCI 容器镜像（支持多架构）
  gen                统一执行当前服务的 Wire 与 Proto 代码生成
  check [--staged]   检查当前服务的 DDD 分层红线、模板与规范状态（支持 --json）
  doctor [--json]    诊断本机开发环境工具链（Go/Git/wire/lint/buf/Docker）
  context [--json]   输出当前工作区或服务的聚合只读上下文快照（适合 AI Agent 一次获取全局状态）
  stack              管理本地多微服务开发工作区，运行 goairix --lang=zh stack help 查看子命令
  skill install      在指定目录安装或升级（--update）项目级 CLI 使用技能
  completion <shell>  输出 zsh、Bash 或 PowerShell 补全脚本
  version [--json]   查看 CLI 和模板版本`

const skillUsage = "goairix skill install [--dir <path>] [--update]"

const moduleUsage = "goairix module add <name> [--dry-run] [--no-wire] [--with-repo]"

const protoUsage = "goairix proto new <name> [--dry-run] [--no-gen]"

const protoAllUsage = "goairix proto new <name> [--dry-run] [--no-gen] | status [--json] | release [patch|minor|major|vX.Y.Z] [--dry-run] [--skip-breaking]"

const usage = "goairix new <name> --go-module <path> [--components <list>] [--dry-run]\ngoairix adopt [--name <name>] [--components <list>] [--skill] [--force] [--dry-run] [--json]\ngoairix add <component...> [--dry-run]\ngoairix upgrade [--dry-run] [--yes|-y]\n" + moduleUsage + "\n" + protoAllUsage + "\ngoairix dev [--config <path>] [--no-watch]\ngoairix build [--tag <tag>] [--platform <list>] [--registry <prefix>] [--format <tpl>] [--image <ref>] [--file <path>] [--build-arg K=V] [--push] [--output <dir>] [--no-cache] [--dry-run] [--json]\ngoairix gen\ngoairix check [--staged] [--json]\ngoairix doctor [--json]\ngoairix context [--json]\n" + stackUsage + "\n" + skillUsage + "\n" + completionUsage + "\ngoairix version [--json]"

// Run executes one command in root. Interactive prompts share flag validation.
func Run(ctx context.Context, root string, args []string, in io.Reader, out io.Writer, tty bool) (result error) {
	// Completion receives the raw words, including an unfinished --lang value.
	if len(args) > 0 && args[0] == "__complete" {
		return writeCompletions(root, args[1:], out)
	}
	lang, args, err := splitLanguage(args)
	if err != nil {
		return err
	}
	defer func() {
		if errors.Is(result, flag.ErrHelp) {
			result = nil
		} else {
			result = lang.Localize(result)
		}
	}()
	if cmd := helpCommand(args); cmd != "" {
		_, err = fmt.Fprintln(out, commandUsage(lang, cmd))
		return err
	}
	help := lang.Text(usage, helpZH) + "\n\n" +
		lang.Text("--lang=en|zh  Prompt language (default: en, or GOAIRIX_LANG)", "--lang=en|zh  提示语言（默认为英文，也可用 GOAIRIX_LANG 设置）")
	if len(args) == 0 {
		return errors.New(help)
	}
	switch args[0] {
	case "help", "-h", "--help":
		if _, err := fmt.Fprintln(out, help); err != nil {
			return err
		}
		return nil
	case "completion":
		return printCompletionScript(lang, args[1:], out)
	case "stack":
		return stackCommand(ctx, lang, root, args[1:], in, out, tty)
	case "skill":
		return installSkill(lang, root, args[1:], out)
	case "version":
		var asJSON bool
		if len(args) > 2 {
			return errors.New(commandUsage(lang, "version"))
		}
		if len(args) == 2 {
			ok, v, ferr := matchBoolFlag(args[1], "json")
			if ferr != nil {
				return ferr
			}
			if !ok {
				return errors.New(commandUsage(lang, "version"))
			}
			asJSON = v
		}
		p, err := scaffold.EmbeddedPack()
		if err != nil {
			return err
		}
		goVer, vcsRev, vcsDirty := readBuildMeta()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				CLIVersion  string                `json:"cli_version"`
				GoVersion   string                `json:"go_version,omitempty"`
				VCSRevision string                `json:"vcs_revision,omitempty"`
				VCSModified bool                  `json:"vcs_modified,omitempty"`
				Template    scaffold.TemplateLock `json:"template"`
			}{
				CLIVersion:  scaffold.Version,
				GoVersion:   goVer,
				VCSRevision: vcsRev,
				VCSModified: vcsDirty,
				Template:    p.Lock,
			})
		}
		verLine := scaffold.Version
		if vcsRev != "" {
			suffix := vcsRev
			if vcsDirty {
				suffix += "+dirty"
			}
			verLine += " (" + suffix + ")"
		}
		if _, err := fmt.Fprintf(out, lang.Text("goairix %s\ntemplates %s sha256=%s\napp %s\n", "goairix %s\n模板 %s sha256=%s\napp %s\n"), verLine, p.Lock.Version, p.Lock.SHA256, p.Lock.AppCommit); err != nil {
			return err
		}
		return nil
	case "new":
		return create(ctx, lang, root, args[1:], in, out, tty)
	case "adopt":
		return runAdoptCommand(ctx, lang, root, args[1:], out)
	case "module":
		return addModule(ctx, lang, root, args[1:], out)
	case "proto":
		return addProto(ctx, lang, root, args[1:], out)
	case "dev":
		return runDev(ctx, lang, root, args[1:], out)
	case "build":
		return runBuildCommand(ctx, lang, root, args[1:], false, out)
	case "gen":
		if len(args) != 1 {
			return errors.New(commandUsage(lang, "gen"))
		}
		return stack.RunServiceGen(ctx, root, lang, out)
	case "check":
		var asJSON, staged bool
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "json"); ok {
				if ferr != nil {
					return ferr
				}
				asJSON = v
			} else if ok, v, ferr := matchBoolFlag(a, "staged"); ok {
				if ferr != nil {
					return ferr
				}
				staged = v
			} else {
				return errors.New(commandUsage(lang, "check"))
			}
		}
		var (
			report check.ServiceReport
			err    error
		)
		if staged {
			report, err = check.CheckServiceStaged(ctx, root)
		} else {
			report, err = check.CheckService(ctx, root)
		}
		if err != nil {
			return err
		}
		if err := check.WriteServiceReport(report, asJSON, lang, out); err != nil {
			return err
		}
		if !report.OK() {
			total := len(report.DDDViolations) + len(report.LocalReplaceViolations)
			return locale.Errorf("service check failed (%d violation(s))", "服务检查未通过（发现 %d 处违规）", total)
		}
		return nil
	case "doctor":
		var asJSON bool
		if len(args) > 2 {
			return errors.New(commandUsage(lang, "doctor"))
		}
		if len(args) == 2 {
			ok, v, ferr := matchBoolFlag(args[1], "json")
			if ferr != nil {
				return ferr
			}
			if !ok {
				return errors.New(commandUsage(lang, "doctor"))
			}
			asJSON = v
		}
		report := check.RunDoctor(ctx, root)
		if err := check.WriteDoctor(report, asJSON, lang, out); err != nil {
			return err
		}
		if !report.OK {
			return locale.Errorf("required developer tools are missing or outdated", "缺少必需的本地开发工具或版本过低")
		}
		return nil
	case "context":
		return runContextCommand(ctx, lang, root, args[1:], false, out)
	case "add":
		return add(ctx, lang, root, args[1:], in, out, tty)
	case "upgrade":
		return upgrade(ctx, lang, root, args[1:], in, out, tty)
	default:
		return fmt.Errorf(lang.Text("unknown command %q\n%s", "未知命令 %q\n%s"), args[0], help)
	}
}

const defaultComponents = "base"

// Expand creation presets before resolving dependencies so projects record concrete components.
func newComponents(value string) []string {
	if value == "" {
		value = defaultComponents
	}
	var components []string
	for name := range strings.SplitSeq(value, ",") {
		name = strings.TrimSpace(name)
		if name == defaultComponents {
			components = append(components, "http", "health")
		} else {
			components = append(components, name)
		}
	}
	return components
}

func create(ctx context.Context, lang locale.Language, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(commandUsage(lang, "new"))
	}
	flags := flag.NewFlagSet("new", flag.ContinueOnError)

	module := flags.String("go-module", "", lang.Text("Go module path", "Go 模块路径"))
	choices := flags.String("components", "", lang.Text("comma-separated component names (default: base; full selects all)", "组件名称，用逗号分隔（默认 base，full 表示全量组件）"))
	database := flags.String("database", "", lang.Text("initial database name for configs/config.yaml (requires database component)", "写入 configs/config.yaml 的初始数据库名（需启用 database 组件）"))
	dry := flags.Bool("dry-run", false, lang.Text("preview project", "预览生成的项目"))
	if err := parseFlags(flags, args[1:], lang, out); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf(lang.Text("unexpected arguments: %v", "多余的参数：%v"), flags.Args())
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	read := newPromptReader(ctx, lang, in, out)
	prompt := func(value *string, key, question, fallback string) error {
		if *value != "" {
			return nil
		}
		if !tty {
			if fallback == "" {
				return fmt.Errorf(lang.Text("non-interactive creation requires %s", "非交互创建需要提供 %s"), key)
			}
			*value = fallback
			return nil
		}
		line, e := read(question)
		if e != nil && (line == "" || !errors.Is(e, io.EOF)) {
			return e
		}
		*value = strings.TrimSpace(line)
		if *value == "" {
			*value = fallback
		}
		return nil
	}
	if err = prompt(module, "--go-module", lang.Text("Go module: ", "Go 模块路径："), ""); err != nil {
		return err
	}
	var selectedComponents []string
	if *choices != "" {
		selectedComponents = newComponents(*choices)
	} else if tty {
		selectedComponents, err = selectComponentsInteractive(ctx, lang, pack.Catalog, componentPickerOptions{
			Defaults:           []string{"http", "health"},
			AllowEmptyFallback: true,
		}, in, out, read)
		if err != nil {
			return err
		}
	} else {
		selectedComponents = newComponents(defaultComponents)
	}
	project, err := scaffold.NewProject(pack, args[0], *module, selectedComponents)
	if err != nil {
		return err
	}
	if db := strings.TrimSpace(*database); db != "" {
		if !project.Has("database") {
			return locale.Errorf("--database requires the database component", "指定 --database 需要同时启用 database 组件")
		}
		if err := stack.ValidateDatabaseName(db); err != nil {
			return err
		}
		project.Database = db
	}
	if _, err := fmt.Fprintf(out, lang.Text("Project: %s\nModule: %s\nComponents: %s\n", "项目：%s\nGo 模块：%s\n组件：%s\n"), filepath.Join(root, project.Name), project.Module, strings.Join(project.Components, ", ")); err != nil {
		return err
	}
	if *dry {
		files, e := pack.Render(project)
		if e != nil {
			return e
		}
		dependencies, err := modfile.Parse("go.mod", files["go.mod"].Data, nil)
		if err != nil {
			return err
		}
		for _, dep := range dependencies.Require {
			if _, err := fmt.Fprintf(out, "require %s %s\n", dep.Mod.Path, dep.Mod.Version); err != nil {
				return err
			}
		}
		paths := slices.Collect(maps.Keys(files))
		outputs, err := scaffold.GeneratedPaths(files)
		if err != nil {
			return err
		}
		paths = append(paths, scaffold.SkillPaths()...)
		paths = append(paths, outputs...)
		slices.Sort(paths)
		for _, p := range paths {
			if _, err := fmt.Fprintln(out, p); err != nil {
				return err
			}
		}
		return nil
	}
	if tty {
		p := stackPrompts{ctx: ctx, lang: lang, read: read, output: out}
		proxyURL, err := p.askProxy(scaffold.GoModuleProbeURL(ctx))
		if err != nil {
			return err
		}
		ctx = scaffold.ContextWithProxy(ctx, proxyURL)
	}
	return scaffold.Create(ctx, root, project)
}

func add(ctx context.Context, lang locale.Language, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	dry := false
	var requested []string
	for _, v := range args {
		if ok, val, ferr := matchBoolFlag(v, "dry-run"); ok {
			if ferr != nil {
				return ferr
			}
			dry = val
		} else if strings.HasPrefix(v, "-") {
			return fmt.Errorf(lang.Text("unknown option %s", "未知选项 %s"), v)
		} else {
			requested = append(requested, v)
		}
	}
	if len(requested) == 0 {
		if !tty {
			return errors.New(lang.Text("goairix add requires at least one component", "goairix add 需要至少一个组件名"))
		}
		pack, err := scaffold.EmbeddedPack()
		if err != nil {
			return err
		}
		projectDir, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		proj, readErr := scaffold.ReadProject(projectDir)
		_ = projectDir.Close()
		if readErr != nil {
			return readErr
		}
		available := orderedComponentOptions(pack.Catalog, proj.Components)
		if len(available) == 0 {
			_, err := fmt.Fprintln(out, lang.Text("All components are already installed.", "所有可用组件均已安装。"))
			return err
		}
		read := newPromptReader(ctx, lang, in, out)
		picked, pickErr := selectComponentsInteractive(ctx, lang, pack.Catalog, componentPickerOptions{
			Existing:           proj.Components,
			AllowEmptyFallback: false,
		}, in, out, read)
		if pickErr != nil {
			return pickErr
		}
		requested = picked
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	changes, err := scaffold.PlanAdd(ctx, root, requested)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("Requested: %s\nAdded: %s\n", "请求的组件：%s\n新增组件：%s\n"), strings.Join(changes.Requested, ", "), strings.Join(changes.Added, ", ")); err != nil {
		return err
	}
	for _, p := range changes.Paths() {
		if _, err := fmt.Fprintln(out, p); err != nil {
			return err
		}
	}
	for _, p := range changes.Regenerated {
		if _, err := fmt.Fprintln(out, lang.Text("possibly regenerated", "可能重新生成"), p); err != nil {
			return err
		}
	}
	for _, p := range changes.PossiblyRemoved {
		if _, err := fmt.Fprintln(out, lang.Text("possibly removed", "可能移除"), p); err != nil {
			return err
		}
	}
	for _, k := range changes.ConfigKeys {
		if _, err := fmt.Fprintln(out, lang.Text("config", "配置键"), k); err != nil {
			return err
		}
	}
	for _, n := range changes.Notes {
		if _, err := fmt.Fprintln(out, n.In(lang)); err != nil {
			return err
		}
	}
	if len(changes.Paths()) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("All requested components are already installed.", "所选组件均已安装。")); err != nil {
			return err
		}
		return nil
	}
	if dry {
		return nil
	}
	return scaffold.ApplyAdd(ctx, root, changes)
}

func upgrade(ctx context.Context, lang locale.Language, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	var dry, yes bool
	for _, a := range args {
		if ok, v, ferr := matchBoolFlag(a, "dry-run"); ok {
			if ferr != nil {
				return ferr
			}
			dry = v
		} else if ok, v, ferr := matchYesFlag(a); ok {
			if ferr != nil {
				return ferr
			}
			yes = v
		} else {
			return errors.New(commandUsage(lang, "upgrade"))
		}
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	// Perform a full read-only pre-flight check before modifying any files.
	changes, err := scaffold.PlanUpgrade(ctx, root)
	if err != nil {
		return err
	}
	paths := changes.Paths()
	for _, name := range paths {
		if _, err := fmt.Fprintln(out, name); err != nil {
			return err
		}
	}
	for _, key := range changes.ConfigKeys {
		if _, err := fmt.Fprintf(out, lang.Text("config key %s\n", "配置键 %s\n"), key); err != nil {
			return err
		}
	}
	for _, note := range changes.Notes {
		if _, err := fmt.Fprintf(out, lang.Text("note: %s\n", "提示：%s\n"), note.In(lang)); err != nil {
			return err
		}
	}
	if dry || len(paths) == 0 {
		return nil
	}
	if !yes {
		if !tty {
			return locale.Errorf(
				"pre-flight check passed (%d file(s) to update), but stdin is not interactive; re-run with --yes (-y) to apply",
				"预检通过（预计更新 %d 个文件），但当前非交互终端，未执行写入；请附加 --yes（或 -y）确认升级",
				len(paths),
			)
		}
		prompts := stackPrompts{ctx: ctx, lang: lang, in: in, read: newPromptReader(ctx, lang, in, out), output: out}
		question := fmt.Sprintf(
			lang.Text(
				"Pre-flight check passed (%d file(s) to update). Proceed with upgrade?",
				"预检通过（预计更新 %d 个文件），确认执行升级？",
			),
			len(paths),
		)
		ok := prompts.yes(question, false)
		if prompts.err != nil {
			return prompts.err
		}
		if !ok {
			_, _ = fmt.Fprintln(out, lang.Text(
				"Upgrade cancelled; no files were modified.",
				"已取消升级，未修改任何文件。",
			))
			return nil
		}
	}
	return scaffold.ApplyAdd(ctx, root, changes)
}

func runDev(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	f := flag.NewFlagSet("dev", flag.ContinueOnError)
	var opts stack.DevOptions
	f.StringVar(&opts.ConfigPath, "config", "", lang.Text("path to config YAML", "配置文件路径"))
	f.BoolVar(&opts.NoWatch, "no-watch", false, lang.Text("run once without watching for file changes", "仅运行一次，不监听文件变更"))
	if err := parseFlags(f, args, lang, out); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New(commandUsage(lang, "dev"))
	}
	return stack.RunSingleDev(ctx, root, opts, lang, out, out)
}

func addModule(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	if len(args) < 2 || args[0] != "add" {
		return errors.New(commandUsage(lang, "module add"))
	}
	var dry, noWire, withRepo bool
	var name string
	for _, arg := range args[1:] {
		if ok, v, ferr := matchBoolFlag(arg, "dry-run"); ok {
			if ferr != nil {
				return ferr
			}
			dry = v
		} else if ok, v, ferr := matchBoolFlag(arg, "no-wire"); ok {
			if ferr != nil {
				return ferr
			}
			noWire = v
		} else if ok, v, ferr := matchBoolFlag(arg, "with-repo"); ok {
			if ferr != nil {
				return ferr
			}
			withRepo = v
		} else if strings.HasPrefix(arg, "-") {
			return errors.New(commandUsage(lang, "module add"))
		} else if name == "" {
			name = arg
		} else {
			return errors.New(commandUsage(lang, "module add"))
		}
	}
	if name == "" {
		return errors.New(commandUsage(lang, "module add"))
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	changes, err := scaffold.PlanModuleWithOptions(ctx, root, name, scaffold.ModuleOptions{WithRepo: withRepo})
	if err != nil {
		return err
	}
	for _, name := range changes.Paths() {
		if _, err := fmt.Fprintln(out, name); err != nil {
			return err
		}
	}
	if dry {
		return nil
	}
	if err := scaffold.ApplyAdd(ctx, root, changes); err != nil {
		return err
	}
	if !noWire {
		if _, err := stack.TryRunWire(ctx, root, out); err != nil {
			return fmt.Errorf("wire: %w", err)
		}
	}
	return writeModuleNextSteps(out, lang, name, changes.Paths())
}

func writeModuleNextSteps(out io.Writer, lang locale.Language, name string, paths []string) error {
	title := strings.ToUpper(name[:1]) + name[1:]
	var steps []string
	var hasHTTP, hasGRPC, hasDB, hasWS, hasMQ bool
	for _, p := range paths {
		switch {
		case strings.HasPrefix(p, "internal/interfaces/http/handler/"+name+"/"):
			hasHTTP = true
		case p == "internal/interfaces/grpc/service/"+name+".go":
			hasGRPC = true
		case strings.HasPrefix(p, "internal/infrastructure/persistence/entity/"+name+"/"):
			hasDB = true
		case strings.HasPrefix(p, "internal/interfaces/websocket/"+name+"/"):
			hasWS = true
		case strings.HasPrefix(p, "internal/application/"+name+"/event/handler/"):
			hasMQ = true
		}
	}
	if hasHTTP {
		steps = append(steps, fmt.Sprintf(lang.Text(
			"  - HTTP: add %sHandler to internal/interfaces/http/register.go and mount routes in internal/interfaces/http/router/router.go",
			"  - HTTP：在 internal/interfaces/http/register.go 注册 %sHandler，并在 internal/interfaces/http/router/router.go 挂载路由",
		), title))
	}
	if hasGRPC {
		steps = append(steps, fmt.Sprintf(lang.Text(
			"  - gRPC: run `goairix proto new %s`, embed Unimplemented%sServiceServer, then bind & return RegisterMetadata() in internal/interfaces/grpc/grpc.go",
			"  - gRPC：执行 `goairix proto new %s`，嵌入 Unimplemented%sServiceServer，并在 internal/interfaces/grpc/grpc.go 的 Bind() 中绑定并 return RegisterMetadata()",
		), name, title))
	}
	if hasDB {
		steps = append(steps, fmt.Sprintf(lang.Text(
			"  - Database: register a migration for the %s table in internal/infrastructure/migration/migration.go",
			"  - Database：在 internal/infrastructure/migration/migration.go 中为 %s 表注册迁移脚本",
		), name))
	}
	if hasWS {
		steps = append(steps, lang.Text(
			"  - WebSocket: mount the new handler in internal/interfaces/websocket/",
			"  - WebSocket：在 internal/interfaces/websocket/ 中挂载新处理器",
		))
	}
	if hasMQ {
		steps = append(steps, lang.Text(
			"  - MQ: subscribe the new event handler in your event consumer registry",
			"  - MQ：在事件消费者注册表中订阅新事件处理器",
		))
	}
	if len(steps) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(out, lang.Text("\nNext steps (wire providers are registered, now mount entry points and re-run `goairix gen`):", "\n下一步（Wire 依赖已自动注册，挂载以下入口后执行 `goairix gen` 即可生效）：")); err != nil {
		return err
	}
	for _, s := range steps {
		if _, err := fmt.Fprintln(out, s); err != nil {
			return err
		}
	}
	return nil
}

func addProto(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(commandUsage(lang, "proto"))
	}
	switch args[0] {
	case "status":
		asJSON := false
		for _, flagArg := range args[1:] {
			if ok, v, ferr := matchBoolFlag(flagArg, "json"); ok {
				if ferr != nil {
					return ferr
				}
				asJSON = v
			} else {
				return errors.New(commandUsage(lang, "proto status"))
			}
		}
		rep, err := stack.InspectProtoStatus(ctx, root)
		if err != nil {
			return err
		}
		return stack.WriteProtoStatus(rep, asJSON, lang, out)
	case "release":
		var opts stack.ProtoReleaseOptions
		var bump string
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "dry-run"); ok {
				if ferr != nil {
					return ferr
				}
				opts.DryRun = v
			} else if ok, v, ferr := matchBoolFlag(a, "skip-breaking"); ok {
				if ferr != nil {
					return ferr
				}
				opts.SkipBreaking = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "proto release"))
			} else {
				if bump != "" {
					return errors.New(commandUsage(lang, "proto release"))
				}
				bump = a
			}
		}
		return stack.ReleaseProtoContract(ctx, root, bump, opts, lang, out)
	case "new":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "proto new"))
		}
	default:
		return errors.New(commandUsage(lang, "proto"))
	}
	var dry, noGen bool
	var name string
	for _, arg := range args[1:] {
		if ok, v, ferr := matchBoolFlag(arg, "dry-run"); ok {
			if ferr != nil {
				return ferr
			}
			dry = v
		} else if ok, v, ferr := matchBoolFlag(arg, "no-gen"); ok {
			if ferr != nil {
				return ferr
			}
			noGen = v
		} else if strings.HasPrefix(arg, "-") {
			return errors.New(commandUsage(lang, "proto new"))
		} else if name == "" {
			name = arg
		} else {
			return errors.New(commandUsage(lang, "proto new"))
		}
	}
	if name == "" {
		return errors.New(commandUsage(lang, "proto new"))
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	plan, err := scaffold.PlanProto(ctx, root, name)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, plan.Path); err != nil {
		return err
	}
	if dry {
		return nil
	}
	if err := scaffold.ApplyProto(ctx, root, plan); err != nil {
		return err
	}
	if !noGen {
		if err := stack.RunServiceGen(ctx, root, lang, out); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, lang.Text(
		"Tip: bind Register%sServer and return RegisterMetadata() in internal/interfaces/grpc/grpc.go.\nWith etcd registry enabled, other services can call `clients.Dial(\"%s.%s\")` directly (zero config).\nFor static mode without etcd, bind `grpcClients.%s: { target: %s }` in goairix.stack.yaml.\n",
		"提示：请在 internal/interfaces/grpc/grpc.go 的 Bind() 中绑定 Register%sServer 并 return RegisterMetadata()。\n开启本地 etcd 注册中心后，其他服务可直接通过 `clients.Dial(\"%s.%s\")` 零配置发现调用，无需手配 grpcClients；\n纯静态模式（未开 etcd）可在 goairix.stack.yaml 添加 `grpcClients.%s: { target: %s }`。\n",
	), plan.ProtoService, plan.ServiceName, plan.ProtoService, name, plan.ServiceName)
	return err
}

func readBuildMeta() (goVersion, vcsRevision string, vcsModified bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", "", false
	}
	goVersion = info.GoVersion
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) > 12 {
				vcsRevision = s.Value[:12]
			} else {
				vcsRevision = s.Value
			}
		case "vcs.modified":
			vcsModified = s.Value == "true"
		}
	}
	return goVersion, vcsRevision, vcsModified
}

func installSkill(lang locale.Language, root string, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "install" {
		return errors.New(commandUsage(lang, "skill"))
	}
	flags := flag.NewFlagSet("skill install", flag.ContinueOnError)
	dir := flags.String("dir", ".", lang.Text("existing project directory", "已存在的项目目录"))
	update := flags.Bool("update", false, lang.Text("overwrite existing skill with the bundled version", "用内置最新版本覆盖更新已有技能"))
	if err := parseFlags(flags, args[1:], lang, out); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(commandUsage(lang, "skill install"))
	}
	if *dir == "" {
		return errors.New(lang.Text("--dir cannot be empty", "--dir 不能为空"))
	}
	target := *dir
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	project, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer func() { _ = project.Close() }()
	if err := scaffold.InstallSkillWithOptions(project, *update); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, filepath.Join(target, scaffold.SkillPath))
	return err
}
