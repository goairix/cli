package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/version"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/check"
	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
	"github.com/goairix/cli/internal/stackweb"
)

const stackHelpZH = `用法：goairix stack <命令>
  init <名称>            创建本地多微服务开发工作区
  service add <路径>     登记已有服务
  service new <名称>     创建服务并登记
  service remove <别名>  从清单移除服务登记（保留源码目录）
  gateway add|remove     为工作区启用或移除本地托管 HTTP 网关（默认路由前缀 /v1）
  sync [--no-go]         拉齐缺失的 Git 仓库、Go 工具链（.go/ 或本机绑定）、go.work 与 AGENTS.md
  up [别名...]           启动本地开发工作区（支持 --exclude 跳过服务供 IDE 调试，--watch 开启热重载）
  restart <别名|gateway> 重新编译并重启单个服务或托管网关
  logs [目标]            查看服务、网关或本地中间件日志
  status [--json]        查看工作区各服务的运行、端口与 Git 状态
  routes [--json]        查看网关 HTTP 路由表、直连端口与 gRPC 调用拓扑
  context [--json]       输出工作区聚合只读上下文快照（状态、路由、契约、组件与告警，适合 AI Agent）
  dash [别名...]         进入交互式开发控制台（彩色聚合日志 + 快捷键重启/过滤）
  web [--listen 地址]    启动本地 Web 管理控制台（服务启停、实时日志、拓扑、中间件与巡检）
  ide <vscode|goland|all> [--open] 一键生成 IDE 断点调试配置（加 --open 自动打开工作区）
  open [目标]            打印账号并在浏览器打开中间件/网关控制台（gateway/etcd/rabbitmq/minio）
  shell <中间件> [别名]  一键进入本地或外部 postgres/mysql/redis 交互终端
  env <别名|gateway>     输出本机独立运行或 IDE 断点调试所需的参数和环境变量
  test [别名...]         对工作区全部或指定服务运行测试
  build [别名...]        构建工作区全部或指定服务的容器镜像（支持指定架构/多架构与 image 格式配置）
  lint [别名...]         对工作区全部或指定服务运行 Lint
  gen [别名...]          对工作区全部或指定服务运行 Wire / Proto 代码生成
  go [status|list|use|install|env|clean] 管理工作区 Go SDK 版本与本地绑定
  check [--json]         巡检工作区各服务的 DDD 分层、模板版本与 goairix/* 依赖漂移
  upgrade [--dry-run] [--yes] 批量预检并确认后安全升级工作区服务模板与托管网关（可指定服务别名或 gateway）
  deps sync [--dry-run]  统一对齐工作区各服务的 goairix/* 框架依赖版本
  link [调用方 目标服务]  通过工作区 go.work 关联/解绑跨服务 api 契约（静态直连加 --static）
  proto status|sync      查看全工作区 Proto 契约版本状态并同步调用方 go.mod
  down [--clean]         停止工作区进程与本地底座（--clean 同时清理本地数据）`

const stackUsage = "goairix stack init <name> | service add|new|remove | gateway add|remove | sync | up [alias...] [--exclude <list>] [--watch] | restart <alias|gateway> | logs [target] | status [--json] | routes [--json] | context [--json] | dash [alias...] | web [--listen <addr>] [--no-browser] | ide <vscode|goland|all> [--open] | open [target] | shell <postgres|mysql|redis> [alias] | env <alias|gateway> | build [alias...] [--tag <tag>] [--platform <list>] [--push] [--output <dir>] [--dry-run] [--json] | test|lint|gen [alias...] | go [status|list|use|install|env|clean] | check [--json] | upgrade [--dry-run] [--yes|-y] [alias|gateway...] | deps sync [--dry-run] [alias...] | link [<caller> <peer>] [--static] [--unlink] | proto status|sync | down [--clean]"

func stackCommand(ctx context.Context, lang locale.Language, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	help := lang.Text(stackUsage, stackHelpZH)
	if len(args) == 0 {
		return errors.New(help)
	}
	prompts := stackPrompts{ctx: ctx, lang: lang, in: in, read: newPromptReader(ctx, lang, in, out), output: out}
	switch args[0] {
	case "help", "--help", "-h":
		_, err := fmt.Fprintln(out, help)
		return err
	case "init":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "stack init"))
		}
		m := stack.Manifest{SchemaVersion: stack.CurrentSchemaVersion, Name: args[1]}
		f := flag.NewFlagSet("stack init", flag.ContinueOnError)
		f.StringVar(&m.GoVersion, "go-version", "", lang.Text("target Go version for workspace (e.g. 1.26.11)", "工作区目标 Go 版本（如 1.26.11）"))
		f.StringVar(&m.GoModulePrefix, "go-module-prefix", "", lang.Text("default Go module prefix for new services", "新服务的默认 Go 模块前缀"))
		f.StringVar(&m.GoProxy, "go-proxy", "", lang.Text("workspace GOPROXY (e.g. https://goproxy.cn,direct)", "工作区 GOPROXY（如 https://goproxy.cn,direct）"))
		goFlag := f.String("go", "", lang.Text("local Go SDK selection: stack (.go/), system, or /path/to/goroot", "本机 Go SDK 选择：stack（工作区 .go/）、system 或本机 GOROOT 路径"))
		infraFlag := f.String("infra", "", lang.Text("comma-separated local middlewares to enable (etcd,postgres,mysql,redis,rabbitmq,minio)", "要启用的本地中间件列表，逗号分隔（etcd,postgres,mysql,redis,rabbitmq,minio）"))
		databaseFlag := f.String("database", "", lang.Text("optional workspace-wide shared SQL database name (default: isolated DB per service)", "可选：全工作区共享的默认数据库名（留空则按服务名自动建独立库）"))
		if err := parseFlags(f, args[2:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack init"))
		}
		if gv, err := stack.NormalizeGoVersion(m.GoVersion); err != nil {
			return err
		} else {
			m.GoVersion = gv
		}
		var initGoCfg *stack.WorkspaceGoConfig
		if rawGo := strings.TrimSpace(*goFlag); rawGo != "" {
			cfg, err := parseInitGoSelection(ctx, rawGo, m.EffectiveGoVersion())
			if err != nil {
				return err
			}
			initGoCfg = &cfg
		}
		sharedDB := strings.TrimSpace(*databaseFlag)
		if sharedDB != "" {
			if err := stack.ValidateDatabaseName(sharedDB); err != nil {
				return err
			}
		}
		if *infraFlag != "" {
			if err := applyInfraSelection(&m, *infraFlag, true); err != nil {
				return err
			}
		}
		if sharedDB != "" {
			if m.PostgresEnabled() {
				m.Infra.Postgres.Database = sharedDB
			}
			if m.MySQLEnabled() {
				m.Infra.MySQL.Database = sharedDB
			}
		}
		if tty {
			chosenGo, err := prompts.initStack(&m, *infraFlag != "", initGoCfg != nil)
			if err != nil {
				return err
			}
			if chosenGo != nil {
				initGoCfg = chosenGo
			} else if rawGo := strings.TrimSpace(*goFlag); rawGo != "" {
				// Re-validate --go against the final interactive goVersion (e.g. if user bumped goVersion in prompt).
				cfg, err := parseInitGoSelection(ctx, rawGo, m.EffectiveGoVersion())
				if err != nil {
					return err
				}
				initGoCfg = &cfg
			}
		}
		if sharedDB != "" {
			if !m.PostgresEnabled() && !m.MySQLEnabled() {
				return locale.Errorf("--database requires postgres or mysql to be enabled in --infra", "指定 --database 需要同时在 --infra 中启用 postgres 或 mysql")
			}
			if m.PostgresEnabled() && m.Infra.Postgres.Database == "" {
				m.Infra.Postgres.Database = sharedDB
			}
			if m.MySQLEnabled() && m.Infra.MySQL.Database == "" {
				m.Infra.MySQL.Database = sharedDB
			}
		}
		if err := stack.Init(root, m); err != nil {
			return err
		}
		wsDir := filepath.Join(root, m.Name)
		if initGoCfg != nil {
			if err := stack.SaveWorkspaceGoConfig(wsDir, *initGoCfg); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(out, lang.Text("Created workspace", "已创建本地开发工作区"), wsDir); err != nil {
			return err
		}
		if initGoCfg != nil {
			switch initGoCfg.Mode {
			case stack.GoModeStack:
				_, err := fmt.Fprintf(out, lang.Text(
					"Workspace Go toolchain: stack private .go/ (%s) — run `goairix stack go install` now or auto-download on first `service new` / `stack up`.\n",
					"工作区 Go 工具链：私有 .go/（%s）——可运行 `goairix stack go install` 预先下载，或在首次 `service new` / `stack up` 时自动准备。\n",
				), m.EffectiveGoVersion())
				return err
			case stack.GoModeLocal:
				_, err := fmt.Fprintf(out, lang.Text(
					"Workspace Go toolchain: %s (%s) — `service new` will reuse it automatically.\n",
					"工作区 Go 工具链：%s（%s）——后续 `service new` 将自动沿用，无需重复选择。\n",
				), initGoCfg.Version, initGoCfg.GoRoot)
				return err
			case stack.GoModeSystem:
				_, err := fmt.Fprintln(out, lang.Text(
					"Workspace Go toolchain: system PATH — `service new` will reuse it automatically.",
					"工作区 Go 工具链：系统 PATH——后续 `service new` 将自动沿用，无需重复选择。",
				))
				return err
			}
		}
		return nil
	case "service":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "stack service"))
		}
		if args[1] == "remove" {
			if len(args) > 3 || (len(args) == 3 && strings.HasPrefix(args[2], "-")) {
				return errors.New(commandUsage(lang, "stack service remove"))
			}
			alias := ""
			if len(args) == 3 {
				alias = args[2]
			} else if tty {
				picked, err := prompts.pickRegisteredService(
					root,
					"Select service to remove", "选择要移除的服务",
					"Service to remove", "移除服务",
				)
				if err != nil {
					return err
				}
				alias = picked
			} else {
				return errors.New(commandUsage(lang, "stack service remove"))
			}
			if err := stack.RemoveService(ctx, root, alias); err != nil {
				return err
			}
			_, err := fmt.Fprintf(out, lang.Text("Removed service %s from %s\n", "已将服务 %s 从 %s 移除\n"), alias, stack.ManifestFile)
			return err
		}
		if len(args) < 3 {
			return errors.New(commandUsage(lang, "stack service"))
		}
		f := flag.NewFlagSet("stack service "+args[1], flag.ContinueOnError)
		dry := f.Bool("dry-run", false, lang.Text("validate without writing", "预览修改"))
		repo := f.String("repo", "", lang.Text("repository to clone if missing", "本地缺失时克隆的仓库地址"))
		branch := f.String("branch", "", lang.Text("branch to clone", "克隆的分支"))
		database := f.String("database", "", lang.Text("database name override for this service (default: workspace shared DB or service name)", "当前服务的数据库名（留空使用工作区共享库或按服务名隔离）"))
		choose := func(a stack.ServiceAttachment) (stack.Service, error) {
			if *repo != "" || *branch != "" {
				a.Binding.Repo, a.Binding.Branch = *repo, *branch
				if err := a.Binding.ValidateSource(); err != nil {
					return a.Binding, err
				}
			}
			if db := strings.TrimSpace(*database); db != "" {
				if !a.HasComponent("database") {
					return a.Binding, locale.Errorf("--database requires the database component", "指定 --database 需要该服务启用 database 组件")
				}
				if err := stack.ValidateDatabaseName(db); err != nil {
					return a.Binding, err
				}
				a.Binding.Database = db
			}
			return prompts.attachBindings(a, tty)
		}
		switch args[1] {
		case "add":
			as := f.String("as", "", lang.Text("service alias", "服务别名"))
			if err := parseFlags(f, args[3:], lang, out); err != nil {
				return err
			}
			if f.NArg() != 0 {
				return errors.New(lang.Text("unexpected service add arguments", "service add 收到了多余的参数"))
			}
			if err := stack.AttachService(ctx, root, args[2], *as, choose, *dry); err != nil {
				return err
			}
		case "new":
			module := f.String("go-module", "", lang.Text("Go module", "Go 模块路径"))
			components := f.String("components", "", lang.Text("comma-separated components (default: base; full selects all)", "组件名，用逗号分隔（默认 base，full 表示全量组件）"))
			dir := f.String("dir", "", lang.Text("new destination", "新服务目录"))
			if err := parseFlags(f, args[3:], lang, out); err != nil {
				return err
			}
			if f.NArg() != 0 {
				return errors.New(lang.Text("unexpected service new arguments", "service new 收到了多余的参数"))
			}
			var choices []string
			if *components != "" {
				choices = newComponents(*components)
			}
			if tty {
				p := &prompts
				if *module == "" {
					m, err := stack.Load(root)
					if err != nil {
						return err
					}
					if m.GoModulePrefix == "" {
						*module = p.ask(lang.Text("Go module", "Go 模块路径"), "")
					}
				}
				if p.err != nil {
					return p.err
				}
				if len(choices) == 0 {
					pack, err := scaffold.EmbeddedPack()
					if err != nil {
						return err
					}
					picked, err := selectComponentsInteractive(ctx, lang, pack.Catalog, componentPickerOptions{
						Defaults:           []string{"http", "health"},
						AllowEmptyFallback: true,
					}, in, out, p.read)
					if err != nil {
						return err
					}
					choices = picked
				}
			}
			if len(choices) == 0 {
				choices = newComponents(*components)
			}
			if *dry {
				message, err := stack.PreviewNewService(ctx, root, args[2], *module, *dir, choices, choose)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(out, message.In(lang))
				return err
			}
			var chooseGo stack.LocalGoChoice
			var askProxy stack.ProxyPrompt
			if tty {
				if !stack.HasConfiguredWorkspaceGo(root) {
					chooseGo = prompts.selectGoForStack(root)
				}
				askProxy = prompts.askProxy
			}
			runCtx := stack.WithProgressOutput(ctx, out, lang, tty)
			if err := stack.ApplyNewServiceWithProxy(runCtx, root, args[2], *module, *dir, choices, choose, chooseGo, askProxy, false); err != nil {
				return err
			}
		default:
			return errors.New(lang.Text("expected service add, new, or remove", "请使用 service add、new 或 remove"))
		}
		if *dry {
			_, err := fmt.Fprintln(out, lang.Text("Validated service", "已验证服务"), args[2])
			return err
		}
		_, err := fmt.Fprintf(out, lang.Text("Registered service %s in %s\n", "已将服务 %s 登记到 %s\n"), args[2], stack.ManifestFile)
		return err
	case "gateway":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "stack gateway"))
		}
		switch args[1] {
		case "remove":
			if len(args) != 2 {
				return errors.New(commandUsage(lang, "stack gateway remove"))
			}
			if err := stack.RemoveGateway(root); err != nil {
				return err
			}
			_, err := fmt.Fprintf(out, lang.Text("Removed gateway from %s (source directory kept on disk)\n", "已从 %s 移除托管网关配置（本地源码目录已保留）\n"), stack.ManifestFile)
			return err
		case "add":
			f := flag.NewFlagSet("stack gateway add", flag.ContinueOnError)
			gwPath := f.String("path", "", lang.Text("gateway source directory (default ./gateway)", "网关源码目录（默认 ./gateway）"))
			listen := f.String("listen", "", lang.Text("gateway listen address (default 127.0.0.1:8080)", "网关监听地址（默认 127.0.0.1:8080）"))
			routePrefix := f.String("route-prefix", "", lang.Text("global entry route prefix (default /v1; pass '-' or '' for none)", "全局入口路由前缀（默认 /v1；传 '-' 或 '' 表示不设前缀）"))
			discovery := f.String("discovery", "", lang.Text("upstream discovery mode: static or registry", "上游发现模式：static 或 registry"))
			configMode := f.String("config-mode", "", lang.Text("gateway config mode: local or etcd", "网关配置模式：local 或 etcd"))
			repo := f.String("repo", "", lang.Text("custom gateway git repository URL", "自定义网关 Git 仓库地址"))
			branch := f.String("branch", "", lang.Text("branch to clone for custom gateway repo", "自定义网关仓库分支"))
			if err := parseFlags(f, args[2:], lang, out); err != nil {
				return err
			}
			if f.NArg() != 0 {
				return errors.New(commandUsage(lang, "stack gateway add"))
			}
			seen := map[string]bool{}
			f.Visit(func(fl *flag.Flag) { seen[fl.Name] = true })

			m, err := stack.Load(root)
			if err != nil {
				return err
			}
			if m.GatewayEnabled() {
				return locale.Errorf(
					"gateway is already configured in %s (remove it first or edit %s directly)",
					"%s 中已配置托管网关（请先执行 `goairix stack gateway remove` 或直接编辑 %s）",
					stack.ManifestFile, stack.ManifestFile,
				)
			}
			g := stack.Gateway{
				Enabled:    true,
				Path:       strings.TrimSpace(*gwPath),
				Repo:       strings.TrimSpace(*repo),
				Branch:     strings.TrimSpace(*branch),
				Listen:     strings.TrimSpace(*listen),
				Discovery:  strings.TrimSpace(*discovery),
				ConfigMode: strings.TrimSpace(*configMode),
			}
			if seen["route-prefix"] {
				rp, err := parseGatewayRoutePrefixInput(*routePrefix)
				if err != nil {
					return err
				}
				g.RoutePrefix = rp
			}
			if tty {
				if !seen["path"] {
					g.Path = prompts.ask(lang.Text("Gateway source directory", "网关源码目录"), "./gateway")
				}
				if !seen["listen"] {
					g.Listen = prompts.askGatewayListen(stack.DefaultGatewayListen)
				}
				if !seen["route-prefix"] {
					g.RoutePrefix = prompts.askGatewayRoutePrefix(stack.DefaultGatewayRoutePrefix)
				}
				if m.EtcdEnabled() {
					if !seen["discovery"] {
						g.Discovery = prompts.askGatewayDiscovery("registry")
					}
					if !seen["config-mode"] {
						g.ConfigMode = prompts.askGatewayConfigMode("etcd")
					}
				}
				if prompts.err != nil {
					return prompts.err
				}
			} else if !seen["route-prefix"] {
				g.RoutePrefix = stack.DefaultGatewayRoutePrefix
			}
			if err := stack.AddGateway(root, g); err != nil {
				return err
			}
			prefixInfo := ""
			if rp := g.EffectiveRoutePrefix(); rp != "" {
				prefixInfo = fmt.Sprintf(" (routePrefix=%s)", rp)
			}
			_, err = fmt.Fprintf(out, lang.Text(
				"Added gateway to %s%s. Run `goairix stack up` or `goairix stack sync` to fetch and start it.\n",
				"已将托管网关添加到 %s%s。运行 `goairix stack up` 或 `goairix stack sync` 即可自动拉取并启动。\n",
			), stack.ManifestFile, prefixInfo)
			return err
		default:
			return errors.New(commandUsage(lang, "stack gateway"))
		}
	case "sync":
		noGo := false
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "no-go"); ok {
				if ferr != nil {
					return ferr
				}
				noGo = v
			} else {
				return errors.New(commandUsage(lang, "stack sync"))
			}
		}
		var askProxy stack.ProxyPrompt
		if tty {
			askProxy = prompts.askProxy
		}
		_, cloned, err := stack.SyncSourcesWithProxy(ctx, root, askProxy)
		if err != nil {
			return err
		}
		_, _, _ = stack.SyncWorkspaceGoWork(root)
		_ = stack.SyncWorkspaceAgentDocs(root)
		stack.RefreshExistingIDEConfigs(root)
		if len(cloned) == 0 {
			if _, err = fmt.Fprintln(out, lang.Text("All workspace repositories are already present.", "工作区中的所有仓库均已就绪。")); err != nil {
				return err
			}
		} else {
			if _, err = fmt.Fprintf(out, lang.Text("Cloned: %s\n", "已克隆：%s\n"), strings.Join(cloned, ", ")); err != nil {
				return err
			}
		}
		if !noGo {
			var chooseGo stack.LocalGoChoice
			if tty {
				chooseGo = prompts.selectGoForStack(root)
			}
			runCtx := stack.WithProgressOutput(ctx, out, lang, tty)
			goStatus, err := stack.EnsureWorkspaceGoSynced(runCtx, root, chooseGo, askProxy)
			if err != nil {
				return err
			}
			if goStatus.ActiveRoot != "" {
				if _, err := fmt.Fprintf(out, lang.Text(
					"Workspace Go toolchain ready: %s (%s)\n",
					"工作区 Go 工具链已就绪：%s（%s）\n",
				), goStatus.ActiveVersion, goStatus.ActiveRoot); err != nil {
					return err
				}
			}
		}
		return nil
	case "up":
		var targets []string
		var excludeRaw []string
		f := flag.NewFlagSet("stack up", flag.ContinueOnError)
		watch := f.Bool("watch", false, lang.Text("watch files and hot-reload changed services", "监听文件变更并自动热重载"))
		f.Func("exclude", lang.Text("comma-separated service aliases to skip (for IDE debugging)", "跳过启动的服务别名（逗号分隔，方便 IDE 断点调试）"), func(v string) error {
			for item := range strings.SplitSeq(v, ",") {
				if item = strings.TrimSpace(item); item != "" {
					excludeRaw = append(excludeRaw, item)
				}
			}
			return nil
		})
		// Support positional targets before or after flags.
		var flagArgs []string
		for i := 1; i < len(args); i++ {
			a := args[i]
			if strings.HasPrefix(a, "-") {
				flagArgs = append(flagArgs, a)
				if (a == "-exclude" || a == "--exclude") && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			} else {
				targets = append(targets, a)
			}
		}
		if err := parseFlags(f, flagArgs, lang, out); err != nil {
			return err
		}
		targets = append(targets, f.Args()...)
		opts := stack.UpOptions{Targets: targets, Exclude: excludeRaw}
		if tty {
			opts.AskProxy = prompts.askProxy
		}
		runCtx := stack.WithProgressOutput(ctx, out, lang, tty)
		if *watch {
			return stack.UpAndWatchConsole(runCtx, root, opts, lang, in, out, tty)
		}
		return stack.Up(runCtx, root, opts, lang, out)
	case "down":
		f := flag.NewFlagSet("stack down", flag.ContinueOnError)
		clean := f.Bool("clean", false, lang.Text("also remove local etcd volumes and runtime cache", "同时清理本地 etcd 数据卷和运行缓存"))
		if err := parseFlags(f, args[1:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack down"))
		}
		return stack.Down(ctx, root, *clean, lang, out)
	case "restart":
		if len(args) > 2 || (len(args) == 2 && strings.HasPrefix(args[1], "-")) {
			return errors.New(commandUsage(lang, "stack restart"))
		}
		target := ""
		if len(args) == 2 {
			target = args[1]
		} else if tty {
			picked, err := prompts.pickRestartTarget(root)
			if err != nil {
				return err
			}
			target = picked
		} else {
			return errors.New(commandUsage(lang, "stack restart"))
		}
		return stack.Restart(ctx, root, target, lang, out)
	case "logs":
		var target string
		flagStart := 1
		if len(args) >= 2 && !strings.HasPrefix(args[1], "-") {
			target = args[1]
			flagStart = 2
		}
		f := flag.NewFlagSet("stack logs", flag.ContinueOnError)
		var opts stack.LogOptions
		f.BoolVar(&opts.Follow, "f", false, lang.Text("follow log output", "持续跟踪日志输出"))
		f.BoolVar(&opts.Follow, "follow", false, lang.Text("follow log output", "持续跟踪日志输出"))
		f.BoolVar(&opts.Timestamps, "timestamps", false, lang.Text("show timestamps", "显示时间戳"))
		f.StringVar(&opts.Tail, "tail", "", lang.Text("number of lines to show from the end of the logs", "从末尾显示的日志行数"))
		f.StringVar(&opts.Since, "since", "", lang.Text("show logs since timestamp or relative duration", "显示指定时间点或时长之后的日志"))
		if err := parseFlags(f, args[flagStart:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack logs"))
		}
		return stack.Logs(ctx, root, target, opts, out, out)
	case "status":
		var asJSON bool
		if len(args) > 2 {
			return errors.New(commandUsage(lang, "stack status"))
		}
		if len(args) == 2 {
			ok, v, ferr := matchBoolFlag(args[1], "json")
			if ferr != nil {
				return ferr
			}
			if !ok {
				return errors.New(commandUsage(lang, "stack status"))
			}
			asJSON = v
		}
		if asJSON {
			return stack.StatusJSON(ctx, root, lang, out)
		}
		return stack.Status(ctx, root, lang, out)
	case "env":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New(commandUsage(lang, "stack env"))
		}
		f := flag.NewFlagSet("stack env", flag.ContinueOnError)
		format := f.String("format", "shell", lang.Text("output format: shell, env, or json", "输出格式：shell、env 或 json"))
		if err := parseFlags(f, args[2:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack env"))
		}
		info, err := stack.ResolveServiceEnv(root, args[1])
		if err != nil {
			return err
		}
		return writeServiceEnv(info, *format, out)
	case "build":
		return runBuildCommand(ctx, lang, root, args[1:], true, out)
	case "test", "lint", "gen":
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack "+args[0]))
			}
		}
		return stack.WorkspaceRun(ctx, root, args[0], args[1:], lang, out)
	case "go":
		return runStackGo(ctx, lang, root, args[1:], out, &prompts, tty)
	case "check":
		var asJSON bool
		if len(args) > 2 {
			return errors.New(commandUsage(lang, "stack check"))
		}
		if len(args) == 2 {
			ok, v, ferr := matchBoolFlag(args[1], "json")
			if ferr != nil {
				return ferr
			}
			if !ok {
				return errors.New(commandUsage(lang, "stack check"))
			}
			asJSON = v
		}
		report, err := check.CheckWorkspace(ctx, root)
		if err != nil {
			return err
		}
		if err := check.WriteWorkspaceReport(report, asJSON, lang, out); err != nil {
			return err
		}
		if !report.OK() {
			return locale.Errorf("workspace check failed", "工作区巡检未通过")
		}
		return nil
	case "ide":
		var target string
		openIDE := false
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "open"); ok {
				if ferr != nil {
					return ferr
				}
				openIDE = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack ide"))
			} else if target == "" {
				target = a
			} else {
				return errors.New(commandUsage(lang, "stack ide"))
			}
		}
		if target == "" {
			if !tty {
				return errors.New(commandUsage(lang, "stack ide"))
			}
			picked, err := prompts.pickIDETarget()
			if err != nil {
				return err
			}
			target = picked
		}
		res, err := stack.GenerateIDEConfigs(root, target)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, lang.Text("Generated IDE debug configs for %s:\n", "已为 %s 生成 IDE 调试配置：\n"), strings.Join(res.Services, ", ")); err != nil {
			return err
		}
		for _, f := range res.Files {
			if _, err := fmt.Fprintf(out, "  - %s\n", f); err != nil {
				return err
			}
		}
		if openIDE {
			if err := stack.OpenIDE(ctx, root, target); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, lang.Text("Launched IDE for workspace %s.\n", "已自动拉起 IDE 打开工作区：%s\n"), root); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, lang.Text(
				"Next: run `goairix stack up --exclude <alias>` (or stop the service with `x` in `stack dash`), then click Debug on `goairix: <alias>` in your IDE.",
				"下一步：运行 `goairix stack up --exclude <服务别名>`（或在 `stack dash` 中按 x 停掉该服务），再在 IDE 右上角选择 `goairix: <服务别名>` 点击 Debug。",
			))
			return err
		}
		_, err = fmt.Fprintln(out, lang.Text(
			"Next:\n  1. Open this workspace root directory in your IDE (or re-run with `--open`)\n  2. Run `goairix stack up --exclude <alias>` (or stop the service with `x` in `stack dash`), then click Debug on `goairix: <alias>`",
			"使用步骤：\n  1. 在 IDE 中打开当前工作区根目录（或执行 `goairix stack ide "+target+" --open` 自动打开）\n  2. 运行 `goairix stack up --exclude <服务别名>`（或在 `stack dash` 中按 x 停掉该服务），在 IDE 右上角选择 `goairix: <服务别名>` 点击 Debug",
		))
		return err
	case "open":
		var target string
		noBrowser := false
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "no-browser"); ok {
				if ferr != nil {
					return ferr
				}
				noBrowser = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack open"))
			} else if target == "" {
				target = a
			} else {
				return errors.New(commandUsage(lang, "stack open"))
			}
		}
		return stack.OpenUI(ctx, root, target, noBrowser, lang, out)
	case "shell":
		if len(args) > 3 || (len(args) >= 2 && strings.HasPrefix(args[1], "-")) {
			return errors.New(commandUsage(lang, "stack shell"))
		}
		target := ""
		serviceAlias := ""
		if len(args) >= 2 {
			target = args[1]
			if len(args) == 3 {
				if strings.HasPrefix(args[2], "-") {
					return errors.New(commandUsage(lang, "stack shell"))
				}
				serviceAlias = args[2]
			}
		} else if tty {
			picked, err := prompts.pickShellMiddleware(root)
			if err != nil {
				return err
			}
			target = picked
		} else {
			return errors.New(commandUsage(lang, "stack shell"))
		}
		return stack.RunMiddlewareShell(ctx, root, target, serviceAlias, tty, in, out, out)
	case "routes":
		var asJSON bool
		if len(args) > 2 {
			return errors.New(commandUsage(lang, "stack routes"))
		}
		if len(args) == 2 {
			ok, v, ferr := matchBoolFlag(args[1], "json")
			if ferr != nil {
				return ferr
			}
			if !ok {
				return errors.New(commandUsage(lang, "stack routes"))
			}
			asJSON = v
		}
		rep, err := stack.InspectRoutes(root)
		if err != nil {
			return err
		}
		return stack.WriteRoutes(rep, asJSON, lang, out)
	case "context":
		return runContextCommand(ctx, lang, root, args[1:], true, out)
	case "dash":
		var targets []string
		var flagArgs []string
		for i := 1; i < len(args); i++ {
			a := args[i]
			if strings.HasPrefix(a, "-") {
				flagArgs = append(flagArgs, a)
				if (a == "-tail" || a == "--tail") && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			} else {
				targets = append(targets, a)
			}
		}
		f := flag.NewFlagSet("stack dash", flag.ContinueOnError)
		tail := f.Int("tail", 20, lang.Text("initial trailing log lines per service", "每个服务初始显示的末尾日志行数"))
		if err := parseFlags(f, flagArgs, lang, out); err != nil {
			return err
		}
		targets = append(targets, f.Args()...)
		return stack.RunDashboard(ctx, root, stack.DashOptions{Targets: targets, Tail: *tail, TTY: tty}, lang, in, out)
	case "web":
		f := flag.NewFlagSet("stack web", flag.ContinueOnError)
		listen := f.String("listen", stackweb.DefaultListen, lang.Text("HTTP listen address (default 127.0.0.1:18800)", "Web 控制台监听地址（默认 127.0.0.1:18800）"))
		noBrowser := f.Bool("no-browser", false, lang.Text("do not open the system browser automatically", "不自动打开系统浏览器"))
		if err := parseFlags(f, args[1:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack web"))
		}
		explicitListen := false
		f.Visit(func(fl *flag.Flag) {
			if fl.Name == "listen" {
				explicitListen = true
			}
		})
		return stackweb.Serve(ctx, root, stackweb.Options{
			Listen:         *listen,
			ExplicitListen: explicitListen,
			NoBrowser:      *noBrowser,
			Lang:           lang,
			CLIVersion:     scaffold.Version,
			Out:            out,
		})
	case "upgrade":
		var opts stack.WorkspaceUpgradeOptions
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "dry-run"); ok {
				if ferr != nil {
					return ferr
				}
				opts.DryRun = v
			} else if ok, v, ferr := matchYesFlag(a); ok {
				if ferr != nil {
					return ferr
				}
				opts.AutoConfirm = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack upgrade"))
			} else {
				opts.Targets = append(opts.Targets, a)
			}
		}
		if tty {
			opts.Confirm = func(readyNames []string) (bool, error) {
				question := fmt.Sprintf(
					lang.Text(
						"Pre-flight check passed (%d target(s) to upgrade: %s). Proceed with upgrade?",
						"预检通过（将升级 %d 个目标：%s），确认执行升级？",
					),
					len(readyNames), strings.Join(readyNames, ", "),
				)
				ok := prompts.yes(question, false)
				return ok, prompts.err
			}
		}
		return stack.RunWorkspaceUpgrade(ctx, root, opts, lang, out)
	case "deps":
		if len(args) < 2 || args[1] != "sync" {
			return errors.New(commandUsage(lang, "stack deps"))
		}
		var opts stack.DepsSyncOptions
		for _, a := range args[2:] {
			if ok, v, ferr := matchBoolFlag(a, "dry-run"); ok {
				if ferr != nil {
					return ferr
				}
				opts.DryRun = v
			} else if ok, v, ferr := matchBoolFlag(a, "no-tidy"); ok {
				if ferr != nil {
					return ferr
				}
				opts.NoTidy = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack deps sync"))
			} else {
				opts.Targets = append(opts.Targets, a)
			}
		}
		_, err := stack.RunWorkspaceDepsSync(ctx, root, opts, lang, out)
		return err
	case "link":
		var opts stack.LinkOptions
		var pos []string
		for _, a := range args[1:] {
			if ok, v, ferr := matchBoolFlag(a, "unlink"); ok {
				if ferr != nil {
					return ferr
				}
				opts.Unlink = v
			} else if ok, v, ferr := matchBoolFlag(a, "static"); ok {
				if ferr != nil {
					return ferr
				}
				opts.Static = v
			} else if ok, v, ferr := matchBoolFlag(a, "no-manifest"); ok {
				if ferr != nil {
					return ferr
				}
				opts.NoManifest = v
			} else if ok, v, ferr := matchBoolFlag(a, "no-tidy"); ok {
				if ferr != nil {
					return ferr
				}
				opts.NoTidy = v
			} else if strings.HasPrefix(a, "-") {
				return errors.New(commandUsage(lang, "stack link"))
			} else {
				pos = append(pos, a)
			}
		}
		if len(pos) == 0 && !opts.Unlink {
			links, err := stack.ListLocalLinks(root)
			if err != nil {
				return err
			}
			if len(links) == 0 {
				_, err = fmt.Fprintln(out, lang.Text("No cross-service api contract links in workspace.", "工作区各服务中当前没有跨服务 api 契约关联。"))
				return err
			}
			if _, err := fmt.Fprintln(out, lang.Text("Active cross-service api contract links:", "工作区当前的跨服务 api 契约关联：")); err != nil {
				return err
			}
			for _, l := range links {
				mode := "go.work"
				if l.LegacyReplace {
					mode = "legacy replace"
				}
				ver := l.Version
				if ver == "" {
					ver = "-"
				}
				if _, err := fmt.Fprintf(out, "  - %-14s %s (%s, %s -> %s)\n", l.Caller, l.Module, ver, mode, l.RelPath); err != nil {
					return err
				}
			}
			return nil
		}
		if len(pos) != 2 {
			return errors.New(commandUsage(lang, "stack link"))
		}
		return stack.LinkPeerAPI(ctx, root, pos[0], pos[1], opts, lang, out)
	case "proto":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "stack proto"))
		}
		switch args[1] {
		case "status":
			asJSON := false
			for _, a := range args[2:] {
				if ok, v, ferr := matchBoolFlag(a, "json"); ok {
					if ferr != nil {
						return ferr
					}
					asJSON = v
				} else {
					return errors.New(commandUsage(lang, "stack proto status"))
				}
			}
			rep, err := stack.InspectWorkspaceProto(ctx, root)
			if err != nil {
				return err
			}
			return stack.WriteWorkspaceProtoStatus(rep, asJSON, lang, out)
		case "sync":
			var dryRun bool
			var peers []string
			for _, a := range args[2:] {
				if ok, v, ferr := matchBoolFlag(a, "dry-run"); ok {
					if ferr != nil {
						return ferr
					}
					dryRun = v
				} else if strings.HasPrefix(a, "-") {
					return errors.New(commandUsage(lang, "stack proto sync"))
				} else {
					peers = append(peers, a)
				}
			}
			return stack.SyncWorkspaceProto(ctx, root, peers, dryRun, lang, out)
		default:
			return errors.New(commandUsage(lang, "stack proto"))
		}
	default:
		return fmt.Errorf(lang.Text("unknown stack command %q\n%s", "未知的 stack 命令 %q\n%s"), args[0], help)
	}
}

func writeServiceEnv(info stack.ServiceEnv, format string, out io.Writer) error {
	switch format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(info)
	case "env":
		var envKeys []string
		for k := range info.Env {
			envKeys = append(envKeys, k)
		}
		slices.Sort(envKeys)
		for _, k := range envKeys {
			if _, err := fmt.Fprintf(out, "%s=%s\n", k, info.Env[k]); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(out, "GOAIRIX_CONFIG=%s\n", info.ConfigPath)
		return err
	case "shell":
		if _, err := fmt.Fprintf(out, "WORKDIR=%q\nCONFIG=%q\nARGS=%q\n", info.WorkDir, info.ConfigPath, strings.Join(info.Args, " ")); err != nil {
			return err
		}
		var envKeys []string
		for k := range info.Env {
			envKeys = append(envKeys, k)
		}
		slices.Sort(envKeys)
		for _, k := range envKeys {
			if _, err := fmt.Fprintf(out, "export %s=%q\n", k, info.Env[k]); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported --format %q (use shell, env, or json)", format)
	}
}

type stackPrompts struct {
	ctx           context.Context
	lang          locale.Language
	in            io.Reader
	read          func(string) (string, error)
	output        io.Writer
	probeDirect   func(context.Context, string) bool
	detectProxy   func(context.Context, string) string
	directHosts   map[string]bool
	declinedProxy bool
	err           error
}

func (p *stackPrompts) ask(label, fallback string) string {
	if p.err != nil {
		return ""
	}
	var line string
	line, p.err = p.read(fmt.Sprintf("%s [%s]: ", label, fallback))
	if p.err != nil {
		return ""
	}
	if v := strings.TrimSpace(line); v != "" {
		return v
	}
	return fallback
}

func (p *stackPrompts) askValidated(label, fallback string, validate func(string) (string, error)) string {
	for {
		if p.err != nil {
			return ""
		}
		v := p.ask(label, fallback)
		if p.err != nil {
			return ""
		}
		out, err := validate(v)
		if err == nil {
			return out
		}
		if _, werr := fmt.Fprintln(p.output, p.lang.Localize(err).Error()); werr != nil {
			p.err = werr
			return ""
		}
	}
}

func applyInfraSelection(m *stack.Manifest, raw string, allowEtcd bool) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	for item := range strings.SplitSeq(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(item))
		if name == "" {
			continue
		}
		if m.Infra == nil {
			m.Infra = &stack.Infra{}
		}
		switch name {
		case "etcd":
			if !allowEtcd {
				return locale.Errorf("unknown middleware %q (choose from postgres, mysql, redis, rabbitmq, minio)", "未知中间件 %q（可选：postgres、mysql、redis、rabbitmq、minio）", name)
			}
			if m.Infra.Etcd == nil {
				m.Infra.Etcd = &stack.EtcdInfra{Enabled: true}
			} else {
				m.Infra.Etcd.Enabled = true
			}
		case "postgres":
			m.Infra.Postgres = &stack.PostgresInfra{Enabled: true}
		case "mysql":
			m.Infra.MySQL = &stack.MySQLInfra{Enabled: true}
		case "redis":
			m.Infra.Redis = &stack.RedisInfra{Enabled: true}
		case "rabbitmq":
			m.Infra.RabbitMQ = &stack.RabbitMQInfra{Enabled: true}
		case "minio":
			m.Infra.MinIO = &stack.MinIOInfra{Enabled: true}
		default:
			if allowEtcd {
				return locale.Errorf("unknown middleware %q (choose from etcd, postgres, mysql, redis, rabbitmq, minio)", "未知中间件 %q（可选：etcd、postgres、mysql、redis、rabbitmq、minio）", name)
			}
			return locale.Errorf("unknown middleware %q (choose from postgres, mysql, redis, rabbitmq, minio)", "未知中间件 %q（可选：postgres、mysql、redis、rabbitmq、minio）", name)
		}
	}
	return nil
}

func parseInitGoSelection(ctx context.Context, raw, targetVer string) (stack.WorkspaceGoConfig, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case stack.GoModeStack:
		return stack.WorkspaceGoConfig{Mode: stack.GoModeStack, Version: targetVer}, nil
	case stack.GoModeSystem:
		return stack.WorkspaceGoConfig{Mode: stack.GoModeSystem}, nil
	default:
		sdk, err := stack.InspectGoSDK(ctx, raw)
		if err != nil {
			return stack.WorkspaceGoConfig{}, err
		}
		if version.Compare(sdk.Version, targetVer) < 0 {
			return stack.WorkspaceGoConfig{}, locale.Errorf(
				"Go SDK %s (%s) is below workspace goVersion %s",
				"Go SDK %s（%s）低于工作区要求的版本 %s",
				sdk.Root, sdk.Version, targetVer,
			)
		}
		return stack.WorkspaceGoConfig{Mode: stack.GoModeLocal, Version: sdk.Version, GoRoot: sdk.Root}, nil
	}
}

func parseGatewayRoutePrefixInput(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == "-" || strings.EqualFold(v, "none") {
		return "", nil
	}
	return stack.NormalizeGatewayRoutePrefix(v)
}

func (p *stackPrompts) askGatewayListen(fallback string) string {
	return p.askValidated(p.lang.Text("Gateway listen address", "网关监听地址"), fallback, func(v string) (string, error) {
		host, portStr, err := net.SplitHostPort(v)
		if err != nil || host == "" {
			return "", locale.Errorf("invalid listen address %q (expected host:port, e.g. 127.0.0.1:8080)", "监听地址 %q 无效（需要 主机:端口 格式，例如 127.0.0.1:8080）", v)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", locale.Errorf("invalid listen port in %q (must be 1-65535)", "监听地址 %q 中的端口无效（范围 1-65535）", v)
		}
		return v, nil
	})
}

func (p *stackPrompts) askGatewayRoutePrefix(fallback string) string {
	return p.askValidated(
		p.lang.Text("Gateway global route prefix (e.g. /v1, '-' for none)", "网关全局路由前缀（如 /v1，输入 - 表示不设前缀）"),
		fallback,
		parseGatewayRoutePrefixInput,
	)
}

func (p *stackPrompts) initStack(m *stack.Manifest, infraFromFlag, goFromFlag bool) (*stack.WorkspaceGoConfig, error) {
	if p.yes(p.lang.Text("Enable local HTTP gateway?", "启用本地托管 HTTP 网关？"), true) {
		g := &stack.Gateway{
			Enabled:     true,
			Path:        p.ask(p.lang.Text("Gateway source directory", "网关源码目录"), "./gateway"),
			Listen:      p.askGatewayListen(stack.DefaultGatewayListen),
			RoutePrefix: p.askGatewayRoutePrefix(stack.DefaultGatewayRoutePrefix),
			Discovery:   "static",
		}
		m.Gateway = g
	}
	if !infraFromFlag && p.yes(p.lang.Text("Enable local single-node etcd?", "启用本地单节点 etcd？"), false) {
		etcd := &stack.EtcdInfra{
			Enabled: true,
			UI:      p.yes(p.lang.Text("Enable optional etcd-manager web UI?", "启用可选的 etcd-manager 管理页面？"), false),
		}
		if etcd.UI {
			noSpaces := func(v string) (string, error) {
				if v != "" && strings.ContainsAny(v, " \t\r\n") {
					return "", locale.Errorf("image %q must not contain whitespace", "镜像名称 %q 不能包含空白字符", v)
				}
				return v, nil
			}
			backendImg := p.askValidated(p.lang.Text("etcd-manager backend image (empty = build from official repo)", "etcd-manager 后端镜像（留空则从官方仓库拉取源码构建）"), "", noSpaces)
			frontendImg := p.askValidated(p.lang.Text("etcd-manager frontend image (empty = build from official repo)", "etcd-manager 前端镜像（留空则从官方仓库拉取源码构建）"), "", noSpaces)
			if backendImg != "" || frontendImg != "" {
				etcd.UIImages = &stack.EtcdUIImages{
					Backend:  backendImg,
					Frontend: frontendImg,
				}
			}
		}
		if m.Infra == nil {
			m.Infra = &stack.Infra{}
		}
		m.Infra.Etcd = etcd
	}
	if m.EtcdEnabled() && m.Gateway != nil {
		m.Gateway.Discovery = p.askGatewayDiscovery("static")
		m.Gateway.ConfigMode = p.askGatewayConfigMode("etcd")
	}
	if !infraFromFlag {
		selected := p.askDevMiddlewares()
		if selected != "" {
			_ = applyInfraSelection(m, selected, false)
		}
	}
	if m.PostgresEnabled() || m.MySQLEnabled() || m.RedisEnabled() || m.RabbitMQEnabled() || m.MinIOEnabled() {
		if p.yes(p.lang.Text(
			"Customize middleware settings (external instance, custom image, port, credentials)?",
			"自定义中间件配置（外部实例、自定义镜像、端口、账号密码）？",
		), false) {
			p.customizeMiddlewares(m)
		}
	}
	if m.GoModulePrefix == "" {
		m.GoModulePrefix = p.askValidated(p.lang.Text("Go module prefix for new services (optional)", "新服务的 Go 模块前缀（可选）"), "", stack.NormalizeGoModulePrefix)
	}
	if m.GoProxy == "" {
		m.GoProxy = p.askValidated(p.lang.Text("GOPROXY for this workspace (optional, e.g. https://goproxy.cn,direct)", "工作区 GOPROXY（可选，如 https://goproxy.cn,direct）"), "", stack.NormalizeGoProxy)
	}
	if m.GoVersion == "" {
		m.GoVersion = p.askValidated(p.lang.Text("Workspace Go version (optional, default 1.26.11)", "工作区目标 Go 版本（可选，默认 1.26.11）"), "", stack.NormalizeGoVersion)
	}
	if p.err != nil {
		return nil, p.err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var chosenGo *stack.WorkspaceGoConfig
	if !goFromFlag {
		targetVer := m.EffectiveGoVersion()
		installed := stack.DiscoverLocalGo(p.ctx, "", targetVer)
		selectedRoot, err := p.selectGoWithDefault(installed, false)
		if err != nil {
			return nil, err
		}
		if selectedRoot == "" {
			chosenGo = &stack.WorkspaceGoConfig{Mode: stack.GoModeStack, Version: targetVer}
		} else {
			ver := targetVer
			for _, sdk := range installed {
				if sdk.Root == selectedRoot {
					ver = sdk.Version
					break
				}
			}
			chosenGo = &stack.WorkspaceGoConfig{Mode: stack.GoModeLocal, Version: ver, GoRoot: selectedRoot}
		}
	}
	return chosenGo, p.err
}

func (p *stackPrompts) askOptionalPort(label string, fallback int) int {
	def := ""
	if fallback > 0 {
		def = strconv.Itoa(fallback)
	}
	raw := p.askValidated(label, def, func(v string) (string, error) {
		if v == "" {
			return "", nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return "", locale.Errorf("invalid port %q (must be 1-65535)", "端口 %q 无效（范围 1-65535）", v)
		}
		return v, nil
	})
	if raw == "" {
		return 0
	}
	n, _ := strconv.Atoi(raw)
	return n
}

func (p *stackPrompts) askNoSpace(label, fallback string) string {
	return p.askValidated(label, fallback, func(v string) (string, error) {
		if strings.ContainsAny(v, " \t\r\n") {
			return "", locale.Errorf("value %q must not contain whitespace", "输入 %q 不能包含空白字符", v)
		}
		return v, nil
	})
}

func (p *stackPrompts) customizeMiddlewares(m *stack.Manifest) {
	if m.PostgresEnabled() {
		pg := m.Infra.Postgres
		pg.External = p.yes(p.lang.Text("Use external PostgreSQL instance (no local container)?", "PostgreSQL 使用外部已有实例（不启动本地容器）？"), false)
		if pg.External {
			pg.Host = p.askNoSpace(p.lang.Text("PostgreSQL host", "PostgreSQL 主机地址"), "127.0.0.1")
			pg.Port = p.askOptionalPort(p.lang.Text("PostgreSQL port", "PostgreSQL 端口"), 5432)
		} else {
			pg.Image = p.askNoSpace(p.lang.Text("PostgreSQL image (empty = postgres:17-alpine)", "PostgreSQL 镜像（留空默认 postgres:17-alpine）"), "")
			pg.Port = p.askOptionalPort(p.lang.Text("PostgreSQL host port (empty = auto)", "PostgreSQL 本地端口（留空自动分配）"), 0)
		}
		pg.Username = p.askNoSpace(p.lang.Text("PostgreSQL username (empty = postgres)", "PostgreSQL 用户名（留空默认 postgres）"), "")
		pg.Password = p.ask(p.lang.Text("PostgreSQL password (empty = postgres)", "PostgreSQL 密码（留空默认 postgres）"), "")
		if pg.Database == "" {
			pg.Database = p.askValidated(p.lang.Text("PostgreSQL shared database name (empty = isolated DB per service)", "PostgreSQL 共享数据库名（留空则按服务名自动建独立库）"), "", func(v string) (string, error) {
				if v == "" {
					return "", nil
				}
				if err := stack.ValidateDatabaseName(v); err != nil {
					return "", err
				}
				return v, nil
			})
		}
	}
	if m.MySQLEnabled() {
		my := m.Infra.MySQL
		my.External = p.yes(p.lang.Text("Use external MySQL instance (no local container)?", "MySQL 使用外部已有实例（不启动本地容器）？"), false)
		if my.External {
			my.Host = p.askNoSpace(p.lang.Text("MySQL host", "MySQL 主机地址"), "127.0.0.1")
			my.Port = p.askOptionalPort(p.lang.Text("MySQL port", "MySQL 端口"), 3306)
		} else {
			my.Image = p.askNoSpace(p.lang.Text("MySQL image (empty = mysql:8.4)", "MySQL 镜像（留空默认 mysql:8.4）"), "")
			my.Port = p.askOptionalPort(p.lang.Text("MySQL host port (empty = auto)", "MySQL 本地端口（留空自动分配）"), 0)
		}
		my.Username = p.askNoSpace(p.lang.Text("MySQL username (empty = root)", "MySQL 用户名（留空默认 root）"), "")
		my.Password = p.ask(p.lang.Text("MySQL password (empty = mysql)", "MySQL 密码（留空默认 mysql）"), "")
		if my.Database == "" {
			my.Database = p.askValidated(p.lang.Text("MySQL shared database name (empty = isolated DB per service)", "MySQL 共享数据库名（留空则按服务名自动建独立库）"), "", func(v string) (string, error) {
				if v == "" {
					return "", nil
				}
				if err := stack.ValidateDatabaseName(v); err != nil {
					return "", err
				}
				return v, nil
			})
		}
	}
	if m.RedisEnabled() {
		rd := m.Infra.Redis
		rd.External = p.yes(p.lang.Text("Use external Redis instance (no local container)?", "Redis 使用外部已有实例（不启动本地容器）？"), false)
		if rd.External {
			rd.Host = p.askNoSpace(p.lang.Text("Redis host", "Redis 主机地址"), "127.0.0.1")
			rd.Port = p.askOptionalPort(p.lang.Text("Redis port", "Redis 端口"), 6379)
		} else {
			rd.Image = p.askNoSpace(p.lang.Text("Redis image (empty = redis:7-alpine)", "Redis 镜像（留空默认 redis:7-alpine）"), "")
			rd.Port = p.askOptionalPort(p.lang.Text("Redis host port (empty = auto)", "Redis 本地端口（留空自动分配）"), 0)
		}
		rd.Password = p.ask(p.lang.Text("Redis password (optional)", "Redis 密码（可选）"), "")
	}
	if m.RabbitMQEnabled() {
		mq := m.Infra.RabbitMQ
		mq.External = p.yes(p.lang.Text("Use external RabbitMQ instance (no local container)?", "RabbitMQ 使用外部已有实例（不启动本地容器）？"), false)
		if mq.External {
			mq.Host = p.askNoSpace(p.lang.Text("RabbitMQ host", "RabbitMQ 主机地址"), "127.0.0.1")
			mq.Port = p.askOptionalPort(p.lang.Text("RabbitMQ AMQP port", "RabbitMQ AMQP 端口"), 5672)
		} else {
			mq.Image = p.askNoSpace(p.lang.Text("RabbitMQ image (empty = rabbitmq:4-management-alpine)", "RabbitMQ 镜像（留空默认 rabbitmq:4-management-alpine）"), "")
			mq.Port = p.askOptionalPort(p.lang.Text("RabbitMQ AMQP host port (empty = auto)", "RabbitMQ 本地 AMQP 端口（留空自动分配）"), 0)
			mq.UIPort = p.askOptionalPort(p.lang.Text("RabbitMQ management UI port (empty = auto)", "RabbitMQ 管理页面端口（留空自动分配）"), 0)
		}
		mq.Username = p.askNoSpace(p.lang.Text("RabbitMQ username (empty = guest)", "RabbitMQ 用户名（留空默认 guest）"), "")
		mq.Password = p.ask(p.lang.Text("RabbitMQ password (empty = guest)", "RabbitMQ 密码（留空默认 guest）"), "")
		mq.VHost = p.askNoSpace(p.lang.Text("RabbitMQ vhost (empty = /)", "RabbitMQ vhost（留空默认 /）"), "")
	}
	if m.MinIOEnabled() {
		mi := m.Infra.MinIO
		mi.External = p.yes(p.lang.Text("Use external MinIO/S3 instance (no local container)?", "MinIO 使用外部已有实例（不启动本地容器）？"), false)
		if mi.External {
			mi.Host = p.askNoSpace(p.lang.Text("MinIO host", "MinIO 主机地址"), "127.0.0.1")
			mi.Port = p.askOptionalPort(p.lang.Text("MinIO API port", "MinIO API 端口"), 9000)
		} else {
			mi.Image = p.askNoSpace(p.lang.Text("MinIO image (empty = satantime/minio-server:RELEASE.2024-03-21T23-13-43Z)", "MinIO 镜像（留空默认 satantime/minio-server:RELEASE.2024-03-21T23-13-43Z）"), "")
			mi.Port = p.askOptionalPort(p.lang.Text("MinIO API host port (empty = auto)", "MinIO 本地 API 端口（留空自动分配）"), 0)
			mi.UIPort = p.askOptionalPort(p.lang.Text("MinIO console port (empty = auto)", "MinIO 控制台端口（留空自动分配）"), 0)
		}
		mi.AccessKey = p.askNoSpace(p.lang.Text("MinIO access key (empty = minioadmin)", "MinIO AccessKey（留空默认 minioadmin）"), "")
		mi.SecretKey = p.ask(p.lang.Text("MinIO secret key (empty = minioadmin)", "MinIO SecretKey（留空默认 minioadmin）"), "")
		mi.Bucket = p.askNoSpace(p.lang.Text("MinIO default bucket (empty = workspace name)", "MinIO 默认 Bucket（留空默认工作区名）"), "")
	}
}

func (p *stackPrompts) grpcTargets(m stack.Manifest, s *stack.Service) {
	for {
		key := p.ask(p.lang.Text("gRPC client target key to bind (empty to finish)", "要绑定的 gRPC 客户端目标键（留空结束）"), "")
		if key == "" {
			break
		}
		val := p.askValidated(p.lang.Text("Target service alias or host:port", "目标服务别名或 主机:端口"), "", func(v string) (string, error) {
			if v == "" {
				return "", nil
			}
			if strings.Contains(v, ":") {
				if _, _, err := net.SplitHostPort(v); err != nil {
					return "", locale.Errorf("invalid gRPC address %q (expected host:port)", "gRPC 地址 %q 无效（需要 主机:端口 格式）", v)
				}
				return v, nil
			}
			if _, ok := m.Services[v]; !ok {
				return "", locale.Errorf("unknown service alias %q in workspace (enter an existing service alias or host:port)", "工作区中不存在服务别名 %q（请输入已登记的服务别名或 主机:端口）", v)
			}
			return v, nil
		})
		if val == "" {
			continue
		}
		if s.GRPCClients == nil {
			s.GRPCClients = map[string]stack.GRPCTarget{}
		}
		if strings.Contains(val, ":") {
			s.GRPCClients[key] = stack.GRPCTarget{Address: val}
		} else {
			s.GRPCClients[key] = stack.GRPCTarget{Target: val}
		}
	}
}

func (p *stackPrompts) selectGoForStack(root string) stack.LocalGoChoice {
	preferPrivate := stack.HasPrivateStackSDK(root)
	return func(installed []stack.LocalSDK) (string, error) {
		return p.selectGoWithDefault(installed, preferPrivate)
	}
}

// selectGo offers each compatible SDK once; when compatible local SDKs exist, option 1 is the default.
func (p *stackPrompts) selectGo(installed []stack.LocalSDK) (string, error) {
	return p.selectGoWithDefault(installed, false)
}

func (p *stackPrompts) selectGoWithDefault(installed []stack.LocalSDK, preferPrivate bool) (string, error) {
	if len(installed) > 0 {
		if inFile, outFile, ok := isRealInteractiveTTY(p.in, p.output); ok {
			items := make([]pickerItem, 0, len(installed)+1)
			for _, sdk := range installed {
				items = append(items, pickerItem{
					Value:  sdk.Root,
					Label:  sdk.Version,
					DescEn: sdk.Root,
					DescZh: sdk.Root,
				})
			}
			items = append(items, pickerItem{
				Value:  "",
				Label:  "stack (.go/)",
				DescEn: "Workspace-private Go SDK (download on first use)",
				DescZh: "工作区私有 .go/ 工具链（首次使用时下载）",
			})
			defaultIdx := 0
			if preferPrivate {
				defaultIdx = len(installed)
			}
			picked, err := runSingleSelectTUI(
				p.ctx, p.lang,
				"Choose Go toolchain", "选择 Go 工具链",
				"Go toolchain", "Go 工具链",
				items, defaultIdx, inFile, outFile,
			)
			if err != nil {
				return "", err
			}
			if picked.Value != "" {
				return picked.Value, nil
			}
		} else {
			for i, sdk := range installed {
				if _, err := fmt.Fprintf(p.output, "%d) %s — %s\n", i+1, sdk.Version, sdk.Root); err != nil {
					return "", err
				}
			}
			fallback := "1"
			if preferPrivate {
				fallback = "0"
			}
			label := p.lang.Text("Choose an installed Go SDK (0 = use stack .go/)", "选择本机 Go 工具链（0 表示使用 stack 的 .go/）")
			for {
				answer := p.ask(label, fallback)
				if p.err != nil {
					return "", p.err
				}
				n, err := strconv.Atoi(answer)
				if err == nil && n >= 0 && n <= len(installed) {
					if n == 0 {
						break
					}
					return installed[n-1].Root, nil
				}
				if _, err := fmt.Fprintf(p.output, p.lang.Text("Enter a number from 0 to %d.\n", "请输入 0 到 %d 的编号。\n"), len(installed)); err != nil {
					return "", err
				}
			}
		}
	}
	_, err := fmt.Fprintln(p.output, p.lang.Text("Using the stack SDK in .go/ (download on first use).", "使用 stack 的 .go/ 工具链，首次使用时下载。"))
	return "", err
}

func (p *stackPrompts) askGatewayDiscovery(fallback string) string {
	if p.err != nil {
		return ""
	}
	if inFile, outFile, ok := isRealInteractiveTTY(p.in, p.output); ok {
		items := []pickerItem{
			{
				Value:  "registry",
				Label:  "registry",
				DescEn: "etcd service discovery (recommended)",
				DescZh: "etcd 服务注册发现（推荐）",
			},
			{
				Value:  "static",
				Label:  "static",
				DescEn: "Static localhost ports",
				DescZh: "静态本机端口",
			},
		}
		defaultIdx := 0
		if fallback == "static" {
			defaultIdx = 1
		}
		picked, err := runSingleSelectTUI(
			p.ctx, p.lang,
			"Gateway upstream discovery", "网关上游发现模式",
			"Gateway upstream discovery", "网关上游发现模式",
			items, defaultIdx, inFile, outFile,
		)
		if err != nil {
			p.err = err
			return ""
		}
		return picked.Value
	}
	return p.askValidated(
		p.lang.Text("Gateway upstream discovery (static/registry)", "网关上游发现模式（static 静态 / registry 注册发现）"),
		fallback,
		func(v string) (string, error) {
			if v != "static" && v != "registry" {
				return "", locale.Errorf("invalid discovery mode %q (enter static or registry)", "发现模式 %q 无效（请输入 static 或 registry）", v)
			}
			return v, nil
		},
	)
}

func (p *stackPrompts) askGatewayConfigMode(fallback string) string {
	if p.err != nil {
		return ""
	}
	if inFile, outFile, ok := isRealInteractiveTTY(p.in, p.output); ok {
		items := []pickerItem{
			{
				Value:  "etcd",
				Label:  "etcd",
				DescEn: "Sync to local etcd (hot reload)",
				DescZh: "同步到本地 etcd，支持热更新",
			},
			{
				Value:  "local",
				Label:  "local",
				DescEn: "Local static YAML file",
				DescZh: "本地静态配置文件",
			},
		}
		defaultIdx := 0
		if fallback == "local" {
			defaultIdx = 1
		}
		picked, err := runSingleSelectTUI(
			p.ctx, p.lang,
			"Gateway config mode", "网关配置模式",
			"Gateway config mode", "网关配置模式",
			items, defaultIdx, inFile, outFile,
		)
		if err != nil {
			p.err = err
			return ""
		}
		return picked.Value
	}
	return p.askValidated(
		p.lang.Text("Gateway config mode (etcd/local)", "网关配置模式（etcd 同步到本地 etcd / local 本地文件）"),
		fallback,
		func(v string) (string, error) {
			if v != "etcd" && v != "local" {
				return "", locale.Errorf("invalid config mode %q (enter etcd or local)", "配置模式 %q 无效（请输入 etcd 或 local）", v)
			}
			return v, nil
		},
	)
}

func (p *stackPrompts) askDevMiddlewares() string {
	if p.err != nil {
		return ""
	}
	if inFile, outFile, ok := isRealInteractiveTTY(p.in, p.output); ok {
		items := []pickerItem{
			{Value: "postgres", Label: "postgres", DescEn: "PostgreSQL relational database", DescZh: "PostgreSQL 关系型数据库"},
			{Value: "mysql", Label: "mysql", DescEn: "MySQL relational database", DescZh: "MySQL 关系型数据库"},
			{Value: "redis", Label: "redis", DescEn: "Redis cache & distributed lock", DescZh: "Redis 缓存与分布式锁"},
			{Value: "rabbitmq", Label: "rabbitmq", DescEn: "RabbitMQ message queue (with UI)", DescZh: "RabbitMQ 消息队列（含管理界面）"},
			{Value: "minio", Label: "minio", DescEn: "MinIO S3-compatible object storage", DescZh: "MinIO 对象存储（S3 兼容）"},
		}
		state := newMultiPickerState(
			"Select additional local dev middlewares",
			"选择其他本地开发中间件（可不选，直接回车跳过）",
			items,
			nil,
			nil,
		)
		picked, err := runMultiSelectTUI(
			p.ctx, p.lang,
			"Local dev middlewares", "本地开发中间件",
			state, inFile, outFile,
		)
		if err != nil {
			p.err = err
			return ""
		}
		return strings.Join(picked, ",")
	}
	return p.askValidated(
		p.lang.Text("Additional local dev middlewares (comma-separated: postgres,mysql,redis,rabbitmq,minio; empty = none)", "其他本地开发中间件（逗号分隔：postgres,mysql,redis,rabbitmq,minio，留空不启用）"),
		"",
		func(v string) (string, error) {
			var probe stack.Manifest
			if err := applyInfraSelection(&probe, v, false); err != nil {
				return "", err
			}
			return v, nil
		},
	)
}

func (p *stackPrompts) pickIDETarget() (string, error) {
	items := []pickerItem{
		{
			Value:  "goland",
			Label:  "goland",
			DescEn: "GoLand / JetBrains (.run/ & .idea/)",
			DescZh: "GoLand / JetBrains 调试与 VCS 配置（.run/ 与 .idea/）",
		},
		{
			Value:  "vscode",
			Label:  "vscode",
			DescEn: "VS Code (.vscode/launch.json)",
			DescZh: "VS Code 调试配置（.vscode/launch.json）",
		},
		{
			Value:  "all",
			Label:  "all",
			DescEn: "Generate configs for both GoLand and VS Code",
			DescZh: "同时生成 GoLand 与 VS Code 配置",
		},
	}
	picked, err := selectSingleOption(
		p.ctx, p.lang,
		"Select IDE target", "选择目标 IDE",
		"IDE target", "目标 IDE",
		items, 0, p.in, p.output, p.read,
	)
	if err != nil {
		return "", err
	}
	return picked.Value, nil
}

func (p *stackPrompts) pickRegisteredService(root, titleEn, titleZh, summaryEn, summaryZh string) (string, error) {
	m, err := stack.Load(root)
	if err != nil {
		return "", err
	}
	if len(m.Services) == 0 {
		return "", locale.Errorf("no services registered in %s", "%s 中尚未登记任何服务", stack.ManifestFile)
	}
	aliases := make([]string, 0, len(m.Services))
	for alias := range m.Services {
		aliases = append(aliases, alias)
	}
	slices.Sort(aliases)
	items := make([]pickerItem, 0, len(aliases))
	for _, alias := range aliases {
		svc := m.Services[alias]
		items = append(items, pickerItem{
			Value:  alias,
			Label:  alias,
			DescEn: svc.Path,
			DescZh: svc.Path,
		})
	}
	picked, err := selectSingleOption(
		p.ctx, p.lang,
		titleEn, titleZh,
		summaryEn, summaryZh,
		items, 0, p.in, p.output, p.read,
	)
	if err != nil {
		return "", err
	}
	return picked.Value, nil
}

func (p *stackPrompts) pickRestartTarget(root string) (string, error) {
	m, err := stack.Load(root)
	if err != nil {
		return "", err
	}
	aliases := make([]string, 0, len(m.Services))
	for alias := range m.Services {
		aliases = append(aliases, alias)
	}
	slices.Sort(aliases)
	items := make([]pickerItem, 0, len(aliases)+1)
	for _, alias := range aliases {
		svc := m.Services[alias]
		items = append(items, pickerItem{
			Value:  alias,
			Label:  alias,
			DescEn: svc.Path,
			DescZh: svc.Path,
		})
	}
	if m.GatewayEnabled() {
		listen := m.Gateway.Listen
		if listen == "" {
			listen = stack.DefaultGatewayListen
		}
		items = append(items, pickerItem{
			Value:  "gateway",
			Label:  "gateway",
			DescEn: fmt.Sprintf("HTTP gateway (%s)", listen),
			DescZh: fmt.Sprintf("本地托管 HTTP 网关（%s）", listen),
		})
	}
	if len(items) == 0 {
		return "", locale.Errorf("no services or gateway configured in %s", "%s 中未配置任何服务或网关", stack.ManifestFile)
	}
	picked, err := selectSingleOption(
		p.ctx, p.lang,
		"Select service or gateway to restart", "选择要重启的服务或网关",
		"Restart target", "重启目标",
		items, 0, p.in, p.output, p.read,
	)
	if err != nil {
		return "", err
	}
	return picked.Value, nil
}

func (p *stackPrompts) pickShellMiddleware(root string) (string, error) {
	m, err := stack.Load(root)
	if err != nil {
		return "", err
	}
	var items []pickerItem
	if m.PostgresEnabled() {
		items = append(items, pickerItem{
			Value:  "postgres",
			Label:  "postgres",
			DescEn: "PostgreSQL interactive shell (psql)",
			DescZh: "PostgreSQL 交互终端（psql）",
		})
	}
	if m.MySQLEnabled() {
		items = append(items, pickerItem{
			Value:  "mysql",
			Label:  "mysql",
			DescEn: "MySQL interactive shell (mysql)",
			DescZh: "MySQL 交互终端（mysql）",
		})
	}
	if m.RedisEnabled() {
		items = append(items, pickerItem{
			Value:  "redis",
			Label:  "redis",
			DescEn: "Redis interactive shell (redis-cli)",
			DescZh: "Redis 交互终端（redis-cli）",
		})
	}
	if len(items) == 0 {
		return "", locale.Errorf(
			"no shell-capable middleware (postgres, mysql, redis) is enabled in %s",
			"%s 中未启用可进入交互终端的中间件（postgres / mysql / redis）",
			stack.ManifestFile,
		)
	}
	picked, err := selectSingleOption(
		p.ctx, p.lang,
		"Select middleware shell", "选择要进入的中间件终端",
		"Middleware shell", "中间件终端",
		items, 0, p.in, p.output, p.read,
	)
	if err != nil {
		return "", err
	}
	return picked.Value, nil
}

func (p *stackPrompts) pickWorkspaceGoTarget(root string) (string, error) {
	rep, err := stack.ListWorkspaceGoSDKs(p.ctx, root)
	if err != nil {
		return "", err
	}
	items := make([]pickerItem, 0, len(rep.LocalSDKs)+2)
	defaultIdx := 0

	stackActive := false
	for _, sdk := range rep.PrivateSDKs {
		if sdk.Active {
			stackActive = true
			break
		}
	}
	stackDescEn := fmt.Sprintf("Workspace-private Go SDK (.go/, target %s)", rep.TargetVersion)
	stackDescZh := fmt.Sprintf("工作区私有 Go 工具链（.go/，目标 %s）", rep.TargetVersion)
	if stackActive {
		stackDescEn += " [active]"
		stackDescZh += " [当前]"
	}
	items = append(items, pickerItem{
		Value:  stack.GoModeStack,
		Label:  "stack (.go/)",
		DescEn: stackDescEn,
		DescZh: stackDescZh,
	})

	for _, sdk := range rep.LocalSDKs {
		descEn := sdk.Root
		descZh := sdk.Root
		if rep.ActiveRoot != "" && stack.SameCleanPath(sdk.Root, rep.ActiveRoot) {
			defaultIdx = len(items)
			descEn += " [active]"
			descZh += " [当前]"
		}
		items = append(items, pickerItem{
			Value:  sdk.Root,
			Label:  sdk.Version,
			DescEn: descEn,
			DescZh: descZh,
		})
	}

	items = append(items, pickerItem{
		Value:  stack.GoModeSystem,
		Label:  stack.GoModeSystem,
		DescEn: "Use Go toolchain from system PATH",
		DescZh: "使用系统 PATH 中的 Go 工具链",
	})

	picked, err := selectSingleOption(
		p.ctx, p.lang,
		"Select workspace Go toolchain", "选择工作区 Go 工具链",
		"Go toolchain", "Go 工具链",
		items, defaultIdx, p.in, p.output, p.read,
	)
	if err != nil {
		return "", err
	}
	return picked.Value, nil
}

func probeHostKey(probeURL string) string {
	if u, err := url.Parse(probeURL); err == nil && u.Host != "" {
		return strings.ToLower(u.Host)
	}
	return strings.ToLower(strings.TrimSpace(probeURL))
}

// askProxy resolves network access in three silent-fallback stages:
// 1) try direct connection first;
// 2) if direct fails, silently probe env proxy and local 7890/7897 ports;
// 3) only if both fail, ask the user for a proxy URL.
func (p *stackPrompts) askProxy(probeURL string) (string, error) {
	if p.err != nil {
		return "", p.err
	}
	if p.declinedProxy {
		return "", nil
	}
	hostKey := probeHostKey(probeURL)
	if hostKey != "" && p.directHosts[hostKey] {
		return "", nil
	}

	direct := p.probeDirect
	if direct == nil {
		direct = scaffold.ProbeDirect
	}
	if direct(p.ctx, probeURL) {
		if hostKey != "" {
			if p.directHosts == nil {
				p.directHosts = map[string]bool{}
			}
			p.directHosts[hostKey] = true
		}
		return "", nil
	}

	detect := p.detectProxy
	if detect == nil {
		detect = scaffold.DetectLocalProxy
	}
	if _, err := fmt.Fprintln(p.output, p.lang.Text(
		"Direct connection failed, trying local proxy (7890/7897)…",
		"直连不可达，正在尝试本地代理（7890/7897）…",
	)); err != nil {
		return "", err
	}
	if detected := detect(p.ctx, probeURL); detected != "" {
		_, err := fmt.Fprintf(p.output, p.lang.Text(
			"Automatically using local proxy %s.\n",
			"已自动使用本地代理：%s\n",
		), detected)
		return detected, err
	}

	if _, err := fmt.Fprintln(p.output, p.lang.Text(
		"No working local proxy (7890/7897) was found.",
		"未检测到可用的本地代理（7890/7897）。",
	)); err != nil {
		return "", err
	}
	label := p.lang.Text(
		"Network proxy URL (e.g. http://127.0.0.1:7890, leave empty to try direct)",
		"请输入网络代理地址（如 http://127.0.0.1:7890，留空则继续尝试直连）",
	)
	for {
		raw := p.ask(label, "")
		if p.err != nil {
			return "", p.err
		}
		if raw == "" {
			p.declinedProxy = true
			return "", nil
		}
		validated, err := scaffold.ValidateProxyURL(raw)
		if err != nil {
			if _, werr := fmt.Fprintln(p.output, p.lang.Localize(err).Error()); werr != nil {
				return "", werr
			}
			continue
		}
		return validated, nil
	}
}
