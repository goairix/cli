package stack

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// OpenTarget describes an accessible local web UI / console in the workspace.
type OpenTarget struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Extra    string `json:"extra,omitempty"`
}

// ResolveOpenTargets returns all configured web consoles / HTTP entrypoints for the workspace.
func ResolveOpenTargets(root string) ([]OpenTarget, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return nil, err
	}
	m, err := Load(root)
	if err != nil {
		return nil, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return nil, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		return nil, err
	}
	return buildOpenTargets(root, m, ports), nil
}

func buildOpenTargets(root string, m Manifest, ports AllocatedPorts) []OpenTarget {
	var targets []OpenTarget
	if m.GatewayEnabled() {
		targets = append(targets, OpenTarget{
			Name:  "gateway",
			Label: "HTTP Gateway",
			URL:   "http://" + m.Gateway.EffectiveListen(),
		})
	}
	if m.EtcdUIEnabled() && ports.EtcdUI > 0 {
		pw := ""
		if b, err := os.ReadFile(filepath.Join(managerDir(root), "admin-password")); err == nil {
			pw = string(bytes.TrimSpace(b))
		}
		targets = append(targets, OpenTarget{
			Name:     "etcd",
			Label:    "etcd-manager",
			URL:      fmt.Sprintf("http://127.0.0.1:%d", ports.EtcdUI),
			Username: "admin",
			Password: pw,
		})
	}
	if m.RabbitMQLocal() && ports.RabbitMQUI > 0 {
		mq := m.Infra.RabbitMQ
		targets = append(targets, OpenTarget{
			Name:     "rabbitmq",
			Label:    "RabbitMQ Management",
			URL:      fmt.Sprintf("http://127.0.0.1:%d", ports.RabbitMQUI),
			Username: mq.EffectiveUsername(),
			Password: mq.EffectivePassword(),
			Extra:    "vhost=" + mq.EffectiveVHost(),
		})
	}
	if m.MinIOLocal() && ports.MinIOUI > 0 {
		mi := m.Infra.MinIO
		targets = append(targets, OpenTarget{
			Name:     "minio",
			Label:    "MinIO Console",
			URL:      fmt.Sprintf("http://127.0.0.1:%d", ports.MinIOUI),
			Username: mi.EffectiveAccessKey(),
			Password: mi.EffectiveSecretKey(),
			Extra:    "bucket=" + mi.EffectiveBucket(m.Name),
		})
	}
	return targets
}

// OpenUI prints credentials and opens a workspace console URL in the system browser (or lists all consoles when target is empty).
func OpenUI(ctx context.Context, root, target string, noBrowser bool, lang locale.Language, out io.Writer) error {
	targets, err := ResolveOpenTargets(root)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return locale.Errorf("no web consoles or gateway enabled in this workspace", "当前工作区未启用任何 Web 控制台或托管网关")
	}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "etcd-manager" {
		target = "etcd"
	}
	if target == "" {
		if _, err := fmt.Fprintln(out, lang.Text("Available workspace consoles:", "工作区可用的 Web 控制台：")); err != nil {
			return err
		}
		for _, t := range targets {
			cred := formatTargetCred(t)
			if cred != "" {
				if _, err := fmt.Fprintf(out, "  %-10s %-28s (%s)\n", t.Name, t.URL, cred); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprintf(out, "  %-10s %s\n", t.Name, t.URL); err != nil {
					return err
				}
			}
		}
		_, err := fmt.Fprintln(out, lang.Text("Tip: run `goairix stack open <name>` to open in browser.", "提示：运行 `goairix stack open <名称>` 可直接在浏览器打开。"))
		return err
	}
	for _, t := range targets {
		if t.Name != target {
			continue
		}
		if _, err := fmt.Fprintf(out, "%s: %s\n", t.Label, t.URL); err != nil {
			return err
		}
		if cred := formatTargetCred(t); cred != "" {
			if _, err := fmt.Fprintf(out, lang.Text("Credentials: %s\n", "账号信息：%s\n"), cred); err != nil {
				return err
			}
		}
		if noBrowser {
			return nil
		}
		return openBrowserURL(ctx, t.URL)
	}
	var available []string
	for _, t := range targets {
		available = append(available, t.Name)
	}
	return locale.Errorf("console %q is not enabled in this workspace (available: %s)", "当前工作区未启用控制台 %q（可用：%s）", target, strings.Join(available, ", "))
}

func formatTargetCred(t OpenTarget) string {
	var parts []string
	if t.Username != "" {
		if t.Password != "" {
			parts = append(parts, fmt.Sprintf("%s / %s", t.Username, t.Password))
		} else {
			parts = append(parts, fmt.Sprintf("user=%s", t.Username))
		}
	}
	if t.Extra != "" {
		parts = append(parts, t.Extra)
	}
	return strings.Join(parts, ", ")
}

// OpenBrowserURL launches the system default browser for urlStr without blocking.
func OpenBrowserURL(ctx context.Context, urlStr string) error {
	return openBrowserURL(ctx, urlStr)
}

func openBrowserURL(ctx context.Context, urlStr string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", urlStr)
	case "windows":
		cmd = exec.CommandContext(ctx, "cmd", "/c", "start", "", urlStr)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", urlStr)
	}
	return cmd.Start()
}

// ShellCommandSpec holds the resolved binary, arguments, and extra env vars for attaching to a middleware shell.
type ShellCommandSpec struct {
	Target   string
	Binary   string
	Args     []string
	ExtraEnv []string
	Database string
}

// ResolveShellCommand computes the exact interactive CLI invocation for postgres, mysql, or redis.
func ResolveShellCommand(root, target, serviceAlias string, tty bool) (ShellCommandSpec, error) {
	target = strings.ToLower(strings.TrimSpace(target))
	switch target {
	case "postgres", "mysql", "redis":
	default:
		return ShellCommandSpec{}, locale.Errorf("unsupported shell target %q (choose postgres, mysql, or redis)", "不支持的中间件终端目标 %q（可选：postgres、mysql 或 redis）", target)
	}
	root, err := checkStackDirectory(root)
	if err != nil {
		return ShellCommandSpec{}, err
	}
	m, err := Load(root)
	if err != nil {
		return ShellCommandSpec{}, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return ShellCommandSpec{}, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		return ShellCommandSpec{}, err
	}

	dbName := ""
	if serviceAlias != "" {
		found := false
		for _, s := range plan.Services {
			if s.Alias == serviceAlias {
				found = true
				dbName = s.EffectiveDatabaseName()
				break
			}
		}
		if !found {
			return ShellCommandSpec{}, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", serviceAlias)
		}
	}

	composePath := composeFilePath(root)
	composeExecPrefix := func(envKVs []string, svc string) []string {
		args := []string{"compose", "-f", composePath, "exec"}
		if !tty {
			args = append(args, "-T")
		}
		for _, kv := range envKVs {
			args = append(args, "-e", kv)
		}
		args = append(args, svc)
		return args
	}

	switch target {
	case "postgres":
		if !m.PostgresEnabled() {
			return ShellCommandSpec{}, locale.Errorf("postgres is not enabled in goairix.stack.yaml", "goairix.stack.yaml 未启用 postgres")
		}
		pg := m.Infra.Postgres
		if dbName == "" {
			dbName = "postgres"
		}
		if m.PostgresLocal() {
			if _, err := os.Stat(composePath); err != nil {
				return ShellCommandSpec{}, locale.Errorf("local infra is not started; run `goairix stack up` first", "本地中间件尚未启动，请先运行 `goairix stack up`")
			}
			args := composeExecPrefix([]string{"PGPASSWORD=" + pg.EffectivePassword()}, "postgres")
			args = append(args, "psql", "-U", pg.EffectiveUsername(), "-d", dbName)
			return ShellCommandSpec{Target: target, Binary: "docker", Args: args, Database: dbName}, nil
		}
		return ShellCommandSpec{
			Target:   target,
			Binary:   "psql",
			Args:     []string{"-h", pg.EffectiveHost(), "-p", strconv.Itoa(ports.Postgres), "-U", pg.EffectiveUsername(), "-d", dbName},
			ExtraEnv: []string{"PGPASSWORD=" + pg.EffectivePassword()},
			Database: dbName,
		}, nil

	case "mysql":
		if !m.MySQLEnabled() {
			return ShellCommandSpec{}, locale.Errorf("mysql is not enabled in goairix.stack.yaml", "goairix.stack.yaml 未启用 mysql")
		}
		my := m.Infra.MySQL
		if m.MySQLLocal() {
			if _, err := os.Stat(composePath); err != nil {
				return ShellCommandSpec{}, locale.Errorf("local infra is not started; run `goairix stack up` first", "本地中间件尚未启动，请先运行 `goairix stack up`")
			}
			args := composeExecPrefix([]string{"MYSQL_PWD=" + my.EffectivePassword()}, "mysql")
			args = append(args, "mysql", "-h", "127.0.0.1", "-u", my.EffectiveUsername())
			if dbName != "" {
				args = append(args, dbName)
			}
			return ShellCommandSpec{Target: target, Binary: "docker", Args: args, Database: dbName}, nil
		}
		args := []string{"-h", my.EffectiveHost(), "-P", strconv.Itoa(ports.MySQL), "-u", my.EffectiveUsername()}
		if dbName != "" {
			args = append(args, dbName)
		}
		return ShellCommandSpec{
			Target:   target,
			Binary:   "mysql",
			Args:     args,
			ExtraEnv: []string{"MYSQL_PWD=" + my.EffectivePassword()},
			Database: dbName,
		}, nil

	default: // redis
		if !m.RedisEnabled() {
			return ShellCommandSpec{}, locale.Errorf("redis is not enabled in goairix.stack.yaml", "goairix.stack.yaml 未启用 redis")
		}
		rd := m.Infra.Redis
		if m.RedisLocal() {
			if _, err := os.Stat(composePath); err != nil {
				return ShellCommandSpec{}, locale.Errorf("local infra is not started; run `goairix stack up` first", "本地中间件尚未启动，请先运行 `goairix stack up`")
			}
			args := composeExecPrefix(nil, "redis")
			args = append(args, "redis-cli")
			if rd.Password != "" {
				args = append(args, "-a", rd.Password, "--no-auth-warning")
			}
			return ShellCommandSpec{Target: target, Binary: "docker", Args: args}, nil
		}
		args := []string{"-h", rd.EffectiveHost(), "-p", strconv.Itoa(ports.Redis)}
		if rd.Password != "" {
			args = append(args, "-a", rd.Password, "--no-auth-warning")
		}
		return ShellCommandSpec{Target: target, Binary: "redis-cli", Args: args}, nil
	}
}

// RunMiddlewareShell launches an interactive shell into the workspace's postgres, mysql, or redis instance.
func RunMiddlewareShell(ctx context.Context, root, target, serviceAlias string, tty bool, in io.Reader, out, errOut io.Writer) error {
	spec, err := ResolveShellCommand(root, target, serviceAlias, tty)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath(spec.Binary); err != nil {
		return locale.Errorf("%s not found in PATH", "PATH 中未找到 %s 命令", spec.Binary)
	}
	cmd := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	if len(spec.ExtraEnv) > 0 {
		cmd.Env = append(os.Environ(), spec.ExtraEnv...)
	}
	return cmd.Run()
}
