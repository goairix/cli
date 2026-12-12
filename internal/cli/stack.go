package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

const stackHelpZH = `用法：goairix stack <命令>
  init <名称>         配置网关、服务发现和配置中心
  service add <路径>  登记已有服务
  service new <名称>  创建服务并登记
  plan               预览部署计划
  up [--bootstrap]   启动部署环境
  dev <服务别名>      构建并重载指定服务
  logs <目标>         查看容器日志
  status             查看运行状态
  config render      将服务或托管网关的完整配置写入新文件
  config get         读取服务或网关在 etcd 中的当前配置
  config diff        预览本地配置与 etcd 中远端配置的差异
  config publish     发布服务或托管网关配置
  down               停止部署环境`

const stackUsage = "goairix stack init <name> | service add|new | plan | up [--bootstrap] | dev <alias> | logs <target> | status | config render|get|diff|publish | down"

func terminalOutput(out io.Writer) io.Writer {
	if f, ok := out.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return f
	}
	return nil
}

func stackCommand(ctx context.Context, lang locale.Language, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	help := lang.Text(stackUsage, stackHelpZH)
	if len(args) == 0 {
		return errors.New(help)
	}
	prompts := stackPrompts{lang: lang, read: newPromptReader(ctx, lang, in, out), output: out}
	switch args[0] {
	case "help", "--help", "-h":
		_, err := fmt.Fprintln(out, help)
		return err
	case "init":
		if len(args) < 2 {
			return errors.New(commandUsage(lang, "stack init"))
		}
		m := stack.Manifest{SchemaVersion: 1, Name: args[1]}
		f := flag.NewFlagSet("stack init", flag.ContinueOnError)
		f.StringVar(&m.GoModulePrefix, "go-module-prefix", "", lang.Text("default Go module prefix for new services", "新服务的默认 Go 模块前缀"))
		if err := parseFlags(f, args[2:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack init"))
		}
		if tty {
			if err := prompts.initStack(&m); err != nil {
				return err
			}
		}
		if err := stack.Init(root, m); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, lang.Text("Created stack", "已创建 stack"), filepath.Join(root, m.Name))
		return err
	case "service":
		if len(args) < 3 {
			return errors.New(commandUsage(lang, "stack service"))
		}
		f := flag.NewFlagSet("stack service "+args[1], flag.ContinueOnError)

		dry := f.Bool("dry-run", false, lang.Text("validate without writing", "预览修改"))
		repo := f.String("repo", "", lang.Text("repository to clone if missing", "本地缺失时克隆的仓库地址"))
		branch := f.String("branch", "", lang.Text("branch to clone", "克隆的分支"))
		choose := func(a stack.ServiceAttachment) (stack.Service, error) {
			if *repo != "" || *branch != "" {
				a.Binding.Repo, a.Binding.Branch = *repo, *branch
				if err := a.Binding.ValidateSource(); err != nil {
					return a.Binding, err
				}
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
				if *components == "" {
					*components = p.ask(lang.Text("Components", "组件"), defaultComponents)
				}
				if p.err != nil {
					return p.err
				}
			}
			choices := newComponents(*components)
			if *dry {
				message, err := stack.PreviewNewService(ctx, root, args[2], *module, *dir, choices, choose)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(out, message.In(lang))
				return err
			}
			var chooseGo stack.LocalGoChoice
			if tty {
				chooseGo = prompts.selectGo
			}
			if err := stack.ApplyNewService(ctx, root, args[2], *module, *dir, choices, choose, chooseGo, false); err != nil {
				return err
			}
		default:
			return errors.New(lang.Text("expected service add or new", "请使用 service add 或 service new"))
		}
		if *dry {
			_, err := fmt.Fprintln(out, lang.Text("Validated service", "已验证服务"), args[2])
			return err
		}
		_, err := fmt.Fprintf(out, lang.Text("Registered service %s in %s\n", "已将服务 %s 登记到 %s\n"), args[2], stack.ManifestFile)
		return err
	case "dev":
		if len(args) != 2 {
			return errors.New(commandUsage(lang, "stack dev"))
		}
		return stack.Dev(ctx, root, args[1], lang, out)
	case "logs":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New(commandUsage(lang, "stack logs"))
		}
		f := flag.NewFlagSet("stack logs", flag.ContinueOnError)
		var opts stack.LogOptions
		f.BoolVar(&opts.Follow, "f", false, lang.Text("follow log output", "持续跟踪日志输出"))
		f.BoolVar(&opts.Follow, "follow", false, lang.Text("follow log output", "持续跟踪日志输出"))
		f.BoolVar(&opts.Timestamps, "timestamps", false, lang.Text("show timestamps", "显示时间戳"))
		f.StringVar(&opts.Tail, "tail", "", lang.Text("number of lines to show from the end of the logs", "从末尾显示的日志行数"))
		f.StringVar(&opts.Since, "since", "", lang.Text("show logs since timestamp or relative duration", "显示指定时间点或时长之后的日志"))
		if err := parseFlags(f, args[2:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(commandUsage(lang, "stack logs"))
		}
		return stack.Logs(ctx, root, args[1], opts, out, out)
	case "up":
		if len(args) > 2 || len(args) == 2 && args[1] != "--bootstrap" {
			return errors.New(commandUsage(lang, "stack up"))
		}
		return stack.Up(ctx, root, len(args) == 2, lang, terminalOutput(out))
	case "down":
		if len(args) != 1 {
			return errors.New(commandUsage(lang, "stack down"))
		}
		return stack.Down(ctx, root, lang, terminalOutput(out))
	case "status":
		asJSON := len(args) == 2 && args[1] == "--json"
		if len(args) > 2 || (len(args) == 2 && !asJSON) {
			return errors.New(commandUsage(lang, "stack status"))
		}
		if asJSON {
			return stack.StatusJSON(ctx, root, lang, out)
		}
		if terminalOutput(out) != nil {
			if _, err := fmt.Fprintln(out, lang.Text("Checking Docker and stack status…", "正在查询 Docker 和 stack 状态…")); err != nil {
				return err
			}
		}
		return stack.Status(ctx, root, lang, out)
	case "config":
		if len(args) < 3 {
			return errors.New(commandUsage(lang, "stack config"))
		}
		switch args[1] {
		case "render", "publish", "diff", "get":
		default:
			return errors.New(commandUsage(lang, "stack config"))
		}
		f := flag.NewFlagSet("stack config "+args[1], flag.ContinueOnError)
		var file string
		var force bool
		switch args[1] {
		case "render":
			f.StringVar(&file, "out", "", lang.Text("new output YAML file", "新的输出配置文件"))
		case "get":
			f.StringVar(&file, "out", "", lang.Text("optional output YAML file", "可选的输出配置文件路径"))
			f.BoolVar(&force, "force", false, lang.Text("overwrite an existing --out file", "覆盖已存在的 --out 文件"))
		case "publish", "diff":
			f.StringVar(&file, "file", "", lang.Text("YAML document", "YAML 配置文件"))
		}
		if err := parseFlags(f, args[3:], lang, out); err != nil {
			return err
		}
		if f.NArg() != 0 || (args[1] != "get" && file == "") || (force && file == "") {
			return errors.New(commandUsage(lang, f.Name()))
		}
		switch args[1] {
		case "render":
			return stack.RenderConfig(root, args[2], file)
		case "get":
			return stack.GetConfig(ctx, root, args[2], file, force, out)
		case "diff":
			return stack.DiffConfig(ctx, root, args[2], file, lang, out)
		default:
			return stack.Publish(ctx, root, args[2], file, lang, func(message string) error { _, err := fmt.Fprintln(out, message); return err })
		}
	case "plan":
		asJSON := len(args) == 2 && args[1] == "--json"
		if len(args) > 2 || (len(args) == 2 && !asJSON) {
			return errors.New(commandUsage(lang, "stack plan"))
		}
		m, err := stack.Load(root)
		if err != nil {
			return err
		}
		p, err := stack.PreviewPlan(root, m)
		if err != nil {
			return err
		}
		if asJSON {
			return p.WriteJSON(out)
		}
		_, err = fmt.Fprint(out, p.Description(lang))
		return err
	default:
		return fmt.Errorf(lang.Text("unknown stack command %q\n%s", "未知的 stack 命令 %q\n%s"), args[0], help)
	}
}

type stackPrompts struct {
	lang   locale.Language
	read   func(string) (string, error)
	output io.Writer
	err    error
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

func (p *stackPrompts) backend(m *stack.Manifest, purpose string) string {
	name := p.ask(purpose+p.lang.Text(" backend (use an existing name to share)", "后端名称（填写已有名称可共用后端）"), "shared")
	if _, ok := m.Backends[name]; ok || p.err != nil {
		return name
	}
	mode := p.ask(p.lang.Text("etcd source (managed/external)", "etcd 来源（managed 由 stack 创建，external 接入已有集群）"), "managed")
	if p.err != nil {
		return name
	}
	b := stack.Backend{Driver: "etcd", Mode: mode}
	switch mode {
	case "managed":
		n := p.ask(p.lang.Text("etcd members (1/3)", "etcd 节点数（1 或 3）"), "3")
		if p.err == nil {
			b.Members, p.err = strconv.Atoi(n)
			if p.err != nil {
				p.err = fmt.Errorf(p.lang.Text("invalid etcd member count %q (use 1 or 3)", "etcd 节点数 %q 无效，请输入 1 或 3"), n)
			}
		}
	case "external":
		b.Endpoints = strings.FieldsFunc(p.ask(p.lang.Text("etcd URLs (comma separated)", "etcd 地址（多个 URL 用逗号分隔）"), ""), func(r rune) bool { return r == ',' || r == ' ' })
		b.ClusterID = p.ask(p.lang.Text("Expected hexadecimal cluster ID", "预期的集群 ID（十六进制）"), "")
		b.Auth.UsernameEnv = p.ask(p.lang.Text("Username environment variable", "存放用户名的环境变量名"), "")
		if b.Auth.UsernameEnv != "" {
			b.Auth.PasswordEnv = p.ask(p.lang.Text("Password environment variable", "存放密码的环境变量名"), "")
		}
		b.TLS.CAFile = p.ask(p.lang.Text("CA certificate file (optional)", "CA 证书路径（可选）"), "")
	default:
		p.err = fmt.Errorf(p.lang.Text("unknown backend mode %q", "未知的后端模式 %q"), mode)
	}
	m.Backends[name] = b
	return name
}

func (p *stackPrompts) grpcTargets(s *stack.Service) {
	for {
		key := p.ask(p.lang.Text("Existing gRPC client target to bind (empty to finish)", "要绑定的已有 gRPC 客户端目标（留空结束）"), "")
		if key == "" {
			break
		}
		t := stack.GRPCTarget{Mode: p.ask(p.lang.Text("Target mode (fixed/discovery)", "目标模式（fixed 固定地址，discovery 服务发现）"), "fixed")}
		if t.Mode == "fixed" {
			t.Address = p.ask(p.lang.Text("Target host:port", "目标地址（主机:端口）"), "")
		} else {
			t.ServiceName = p.ask(p.lang.Text("Published gRPC service name", "已注册的 gRPC 服务名"), "")
		}
		if s.GRPCClients == nil {
			s.GRPCClients = map[string]stack.GRPCTarget{}
		}
		s.GRPCClients[key] = t
	}
}

func (p *stackPrompts) initStack(m *stack.Manifest) error {
	m.Backends = map[string]stack.Backend{}
	mode := p.ask(p.lang.Text("HTTP gateway (none/managed/external)", "HTTP 网关（none 关闭，managed 由 stack 创建，external 接入已有网关）"), "none")
	if mode != "none" {
		g := &stack.Gateway{Mode: mode}
		if mode == "external" {
			g.BaseURL = p.ask(p.lang.Text("Gateway URL", "网关 URL"), "")
		} else {
			g.Path = p.ask(p.lang.Text("Gateway source directory", "网关源码目录"), "./gateway")
			g.Repo = p.ask(p.lang.Text("Gateway Git repository (empty for official v0.4.0)", "网关 Git 仓库（留空使用官方 v0.4.0）"), "")
			if g.Repo != "" {
				g.Branch = p.ask(p.lang.Text("Gateway Git branch", "网关 Git 分支"), "main")
			}
			g.Listen = p.ask(p.lang.Text("Gateway listen", "网关监听地址"), "127.0.0.1:8080")
		}
		g.ConfigFrom.Type = p.ask(p.lang.Text("Gateway configuration source (file/etcd)", "完整网关配置来源（file 或 etcd）"), "file")
		if g.ConfigFrom.Type == "etcd" {
			g.ConfigFrom.Backend = p.backend(m, p.lang.Text("gateway configuration", "完整网关配置"))
			g.ConfigFrom.Key = p.ask(p.lang.Text("Complete gateway configuration key", "完整网关配置键"), "/"+m.Name+"/config/gateway.yaml")
		} else if mode == "external" && g.ConfigFrom.Type == "file" {
			g.ConfigFrom.File = p.ask(p.lang.Text("Operator gateway configuration file (relative to the stack, optional)", "维护方提供的完整网关配置文件（相对于 stack 目录，可选）"), "")
		}
		g.Discovery = p.ask(p.lang.Text("Upstreams (static/registry)", "上游服务来源（static 静态地址，registry 服务发现）"), "static")
		if g.Discovery == "registry" {
			m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{
				Backend: p.backend(m, p.lang.Text("HTTP discovery", "HTTP 服务发现")),
				Prefix:  p.ask(p.lang.Text("HTTP registry prefix", "HTTP 注册键前缀"), "/"+m.Name+"/http"),
			}}
		}
		if mode == "external" && g.Discovery == "registry" {
			m.Network = &stack.Network{External: p.ask(p.lang.Text("Docker network shared with the gateway", "与网关共用的 Docker 网络名"), "")}
			g.Pools = map[string]string{}
			for {
				service := p.ask(p.lang.Text("Assigned HTTP pool (app.name, empty to finish)", "已分配的 HTTP 服务池（填写 app.name，留空结束）"), "")
				if service == "" {
					break
				}
				g.Pools[service] = p.ask(p.lang.Text("Pool policy (dedicated/join)", "服务池策略（dedicated 独占，join 加入已有池）"), "dedicated")
			}
		}
		m.Gateway = g
	}
	if p.yes(p.lang.Text("Enable gRPC discovery?", "启用 gRPC 服务发现？"), false) {
		if m.Registry == nil {
			m.Registry = &stack.Registry{}
		}
		m.Registry.GRPC = &stack.RegistryBinding{
			Backend: p.backend(m, p.lang.Text("gRPC discovery", "gRPC 服务发现")),
			Prefix:  p.ask(p.lang.Text("gRPC registry prefix", "gRPC 注册键前缀"), "/"+m.Name+"/grpc"),
		}
	}
	if p.yes(p.lang.Text("Enable remote configuration?", "启用远程配置？"), false) {
		m.ConfigCenter = &stack.ConfigCenter{
			Backend:   p.backend(m, p.lang.Text("configuration", "配置中心")),
			KeyPrefix: p.ask(p.lang.Text("Configuration key prefix", "配置键前缀"), "/"+m.Name+"/config"),
		}
	}
	if m.GoModulePrefix == "" {
		m.GoModulePrefix = p.ask(p.lang.Text("Go module prefix for new services (optional)", "新服务的 Go 模块前缀（可选）"), "")
	}
	if p.err != nil {
		return p.err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	_, err := fmt.Fprint(p.output, (&stack.Plan{Manifest: *m}).Description(p.lang))
	return err
}

// selectGo offers each compatible SDK once; unattended generation uses the stack's private copy.
func (p *stackPrompts) selectGo(installed []stack.LocalSDK) (string, error) {
	if len(installed) > 0 {
		for i, sdk := range installed {
			if _, err := fmt.Fprintf(p.output, "%d) %s — %s\n", i+1, sdk.Version, sdk.Root); err != nil {
				return "", err
			}
		}
		label := p.lang.Text("Choose an installed Go SDK (0 = use stack .go/)", "选择本机 Go 工具链（0 表示使用 stack 的 .go/）")
		for {
			answer := p.ask(label, "0")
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
	_, err := fmt.Fprintln(p.output, p.lang.Text("Using the stack SDK in .go/ (download on first use).", "使用 stack 的 .go/ 工具链，首次使用时下载。"))
	return "", err
}
