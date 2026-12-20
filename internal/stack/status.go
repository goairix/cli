package stack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
)

// WorkspaceStatus is the structured status snapshot for human and --json output.
type WorkspaceStatus struct {
	Name    string          `json:"name"`
	Root    string          `json:"root"`
	Infra   *InfraStatus    `json:"infra,omitempty"`
	Gateway *GatewayStatus  `json:"gateway,omitempty"`
	Services []ServiceStatus `json:"services"`
}

// MiddlewareStatus describes one enabled local or external middleware.
type MiddlewareStatus struct {
	Endpoint string `json:"endpoint"`
	UIURL    string `json:"ui_url,omitempty"`
	External bool   `json:"external,omitempty"`
	Ready    bool   `json:"ready"`
	UIReady  bool   `json:"ui_ready,omitempty"`
}

// InfraStatus describes the optional local single-node infra containers and external middlewares.
type InfraStatus struct {
	EtcdEndpoint string            `json:"etcd_endpoint,omitempty"`
	EtcdReady    bool              `json:"etcd_ready,omitempty"`
	UIEnabled    bool              `json:"ui_enabled,omitempty"`
	UIURL        string            `json:"ui_url,omitempty"`
	UIReady      bool              `json:"ui_ready,omitempty"`
	Postgres     *MiddlewareStatus `json:"postgres,omitempty"`
	MySQL        *MiddlewareStatus `json:"mysql,omitempty"`
	Redis        *MiddlewareStatus `json:"redis,omitempty"`
	RabbitMQ     *MiddlewareStatus `json:"rabbitmq,omitempty"`
	MinIO        *MiddlewareStatus `json:"minio,omitempty"`
}

// GatewayStatus describes the host-native local gateway.
type GatewayStatus struct {
	Path         string `json:"path"`
	Listen       string `json:"listen"`
	Discovery    string `json:"discovery"`
	ConfigMode   string `json:"config_mode"`
	ConfigKey    string `json:"config_key,omitempty"`
	Running      bool   `json:"running"`
	PID          int    `json:"pid,omitempty"`
	Ready        bool   `json:"ready"`
	PendingClone bool   `json:"pending_clone,omitempty"`
	GitBranch    string `json:"git_branch,omitempty"`
	GitDirty     bool   `json:"git_dirty,omitempty"`
}

// ServiceStatus describes one service in the local dev workspace.
type ServiceStatus struct {
	Alias        string       `json:"alias"`
	Name         string       `json:"app_name,omitempty"`
	Path         string       `json:"path"`
	Module       string       `json:"module,omitempty"`
	Running      bool         `json:"running"`
	PID          int          `json:"pid,omitempty"`
	Ready        bool         `json:"ready"`
	PendingClone bool         `json:"pending_clone,omitempty"`
	Route        string       `json:"route,omitempty"`
	Ports        ServicePorts `json:"ports,omitempty"`
	ConfigMode   string       `json:"config_mode"`
	GitBranch    string       `json:"git_branch,omitempty"`
	GitDirty     bool         `json:"git_dirty,omitempty"`
}

// CollectStatus gathers live process, port, infra, and git status for the workspace.
func CollectStatus(ctx context.Context, root string) (WorkspaceStatus, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	m, err := Load(root)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	store, err := loadPIDStore(root)
	if err != nil {
		return WorkspaceStatus{}, err
	}

	report := WorkspaceStatus{
		Name:     m.Name,
		Root:     root,
		Services: make([]ServiceStatus, 0, len(plan.Services)),
	}
	if m.HasAnyInfra() {
		is := &InfraStatus{}
		if m.EtcdEnabled() {
			endpoint := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
			is.EtcdEndpoint = endpoint
			is.EtcdReady = pingEtcd(ctx, endpoint) == nil
			is.UIEnabled = m.EtcdUIEnabled()
			if m.EtcdUIEnabled() {
				uiAddr := fmt.Sprintf("127.0.0.1:%d", ports.EtcdUI)
				is.UIURL = "http://" + uiAddr
				is.UIReady = tcpReachable(uiAddr)
			}
		}
		if m.PostgresEnabled() {
			addr := net.JoinHostPort(m.Infra.Postgres.EffectiveHost(), strconv.Itoa(ports.Postgres))
			is.Postgres = &MiddlewareStatus{Endpoint: addr, External: m.Infra.Postgres.External, Ready: tcpReachable(addr)}
		}
		if m.MySQLEnabled() {
			addr := net.JoinHostPort(m.Infra.MySQL.EffectiveHost(), strconv.Itoa(ports.MySQL))
			is.MySQL = &MiddlewareStatus{Endpoint: addr, External: m.Infra.MySQL.External, Ready: tcpReachable(addr)}
		}
		if m.RedisEnabled() {
			addr := net.JoinHostPort(m.Infra.Redis.EffectiveHost(), strconv.Itoa(ports.Redis))
			is.Redis = &MiddlewareStatus{Endpoint: addr, External: m.Infra.Redis.External, Ready: tcpReachable(addr)}
		}
		if m.RabbitMQEnabled() {
			addr := net.JoinHostPort(m.Infra.RabbitMQ.EffectiveHost(), strconv.Itoa(ports.RabbitMQ))
			ms := &MiddlewareStatus{Endpoint: addr, External: m.Infra.RabbitMQ.External, Ready: tcpReachable(addr)}
			if !m.Infra.RabbitMQ.External && ports.RabbitMQUI > 0 {
				uiAddr := fmt.Sprintf("127.0.0.1:%d", ports.RabbitMQUI)
				ms.UIURL = "http://" + uiAddr
				ms.UIReady = tcpReachable(uiAddr)
			}
			is.RabbitMQ = ms
		}
		if m.MinIOEnabled() {
			addr := net.JoinHostPort(m.Infra.MinIO.EffectiveHost(), strconv.Itoa(ports.MinIO))
			ms := &MiddlewareStatus{Endpoint: "http://" + addr, External: m.Infra.MinIO.External, Ready: tcpReachable(addr)}
			if !m.Infra.MinIO.External && ports.MinIOUI > 0 {
				uiAddr := fmt.Sprintf("127.0.0.1:%d", ports.MinIOUI)
				ms.UIURL = "http://" + uiAddr
				ms.UIReady = tcpReachable(uiAddr)
			}
			is.MinIO = ms
		}
		report.Infra = is
	}
	if m.GatewayEnabled() && plan.Gateway != nil {
		rec := store.Processes["gateway"]
		running := rec.PID > 0 && processAlive(rec.PID)
		listen := m.Gateway.EffectiveListen()
		gs := &GatewayStatus{
			Path:         plan.Gateway.Binding.Path,
			Listen:       listen,
			Discovery:    m.Gateway.EffectiveDiscovery(),
			ConfigMode:   m.EffectiveGatewayConfigMode(),
			Running:      running,
			PendingClone: plan.Gateway.PendingClone,
			Ready:        tcpReachable(listen),
		}
		if gs.ConfigMode == "etcd" {
			gs.ConfigKey = m.GatewayConfigKey()
		}
		if running {
			gs.PID = rec.PID
		}
		if !plan.Gateway.PendingClone {
			gs.GitBranch, gs.GitDirty = gitStatusSummary(ctx, plan.Gateway.Path)
		}
		report.Gateway = gs
	}
	for _, s := range plan.Services {
		rec := store.Processes[s.Alias]
		running := rec.PID > 0 && processAlive(rec.PID)
		sp := ports.Services[s.Alias]
		ss := ServiceStatus{
			Alias:        s.Alias,
			Name:         s.Name,
			Path:         s.Binding.Path,
			Module:       s.Module,
			Running:      running,
			PendingClone: s.PendingClone,
			Ports:        sp,
			ConfigMode:   s.Binding.EffectiveConfigMode(),
		}
		if running {
			ss.PID = rec.PID
		}
		if s.Binding.Route != nil {
			ss.Route = s.Binding.Route.Prefix
		}
		if !s.PendingClone {
			ss.GitBranch, ss.GitDirty = gitStatusSummary(ctx, s.Path)
			ss.Ready = servicePortsReachable(sp)
		}
		report.Services = append(report.Services, ss)
	}
	return report, nil
}

// Status prints a human-readable workspace status report.
func Status(ctx context.Context, root string, lang locale.Language, out io.Writer) error {
	report, err := CollectStatus(ctx, root)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("Workspace: %s (%s)\n", "工作区：%s（%s）\n"), report.Name, report.Root); err != nil {
		return err
	}
	if report.Infra != nil {
		if report.Infra.EtcdEndpoint != "" {
			state := lang.Text("stopped", "未运行")
			if report.Infra.EtcdReady {
				state = lang.Text("ready", "运行中")
			}
			if _, err := fmt.Fprintf(out, lang.Text("Infra etcd: %s (%s)\n", "本地 etcd：%s（%s）\n"), report.Infra.EtcdEndpoint, state); err != nil {
				return err
			}
			if report.Infra.UIEnabled {
				uiState := lang.Text("stopped", "未运行")
				if report.Infra.UIReady {
					uiState = lang.Text("ready", "运行中")
				}
				if _, err := fmt.Fprintf(out, lang.Text("Infra etcd-manager: %s (%s)\n", "etcd-manager：%s（%s）\n"), report.Infra.UIURL, uiState); err != nil {
					return err
				}
			}
		}
		printMW := func(name string, ms *MiddlewareStatus) error {
			if ms == nil {
				return nil
			}
			state := lang.Text("stopped", "未运行")
			if ms.Ready {
				state = lang.Text("ready", "运行中")
			}
			mode := ""
			if ms.External {
				mode = lang.Text(", external", "，外部实例")
			}
			ui := ""
			if ms.UIURL != "" {
				ui = fmt.Sprintf(lang.Text(" ui=%s", " 管理页面=%s"), ms.UIURL)
			}
			_, err := fmt.Fprintf(out, lang.Text("Infra %s: %s (%s%s)%s\n", "中间件 %s：%s（%s%s）%s\n"), name, ms.Endpoint, state, mode, ui)
			return err
		}
		for _, item := range []struct {
			name string
			ms   *MiddlewareStatus
		}{
			{"postgres", report.Infra.Postgres},
			{"mysql", report.Infra.MySQL},
			{"redis", report.Infra.Redis},
			{"rabbitmq", report.Infra.RabbitMQ},
			{"minio", report.Infra.MinIO},
		} {
			if err := printMW(item.name, item.ms); err != nil {
				return err
			}
		}
	}
	if g := report.Gateway; g != nil {
		state := formatRunState(lang, g.Running, g.Ready, g.PID, g.PendingClone)
		gitInfo := formatGitInfo(g.GitBranch, g.GitDirty)
		cfgInfo := "config=" + g.ConfigMode
		if g.ConfigKey != "" {
			cfgInfo += "(" + g.ConfigKey + ")"
		}
		if _, err := fmt.Fprintf(out, lang.Text("Gateway: %s [%s] listen=http://%s discovery=%s %s%s\n", "托管网关：%s [%s] 地址=http://%s 发现=%s %s%s\n"),
			g.Path, state, g.Listen, g.Discovery, cfgInfo, gitInfo); err != nil {
			return err
		}
	}
	if len(report.Services) == 0 {
		_, err := fmt.Fprintln(out, lang.Text("Services: (none)", "服务：（暂无）"))
		return err
	}
	if _, err := fmt.Fprintln(out, lang.Text("Services:", "服务列表：")); err != nil {
		return err
	}
	for _, s := range report.Services {
		state := formatRunState(lang, s.Running, s.Ready, s.PID, s.PendingClone)
		var parts []string
		if s.Ports.HTTP > 0 {
			parts = append(parts, fmt.Sprintf("http=127.0.0.1:%d", s.Ports.HTTP))
		}
		if s.Ports.GRPC > 0 {
			parts = append(parts, fmt.Sprintf("grpc=127.0.0.1:%d", s.Ports.GRPC))
		}
		if s.Ports.WS > 0 {
			parts = append(parts, fmt.Sprintf("ws=127.0.0.1:%d", s.Ports.WS))
		}
		if s.Ports.Health > 0 {
			parts = append(parts, fmt.Sprintf("health=127.0.0.1:%d", s.Ports.Health))
		}
		if s.Route != "" {
			parts = append(parts, "route="+s.Route)
		}
		if s.ConfigMode == "etcd" {
			parts = append(parts, "config=etcd")
		}
		detail := ""
		if len(parts) > 0 {
			detail = " " + strings.Join(parts, " ")
		}
		gitInfo := formatGitInfo(s.GitBranch, s.GitDirty)
		if _, err := fmt.Fprintf(out, "  - %-14s [%s]%s%s\n", s.Alias, state, detail, gitInfo); err != nil {
			return err
		}
	}
	return nil
}

// StatusJSON encodes WorkspaceStatus as formatted JSON.
func StatusJSON(ctx context.Context, root string, _ locale.Language, out io.Writer) error {
	report, err := CollectStatus(ctx, root)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func formatRunState(lang locale.Language, running, ready bool, pid int, pendingClone bool) string {
	if pendingClone {
		return lang.Text("pending clone", "待克隆")
	}
	if running {
		if ready {
			return fmt.Sprintf(lang.Text("running pid=%d", "运行中 pid=%d"), pid)
		}
		return fmt.Sprintf(lang.Text("starting pid=%d", "启动中 pid=%d"), pid)
	}
	if ready {
		return lang.Text("external/IDE", "外部/IDE运行中")
	}
	return lang.Text("stopped", "未运行")
}

func formatGitInfo(branch string, dirty bool) string {
	if branch == "" {
		return ""
	}
	if dirty {
		return fmt.Sprintf(" (git:%s*)", branch)
	}
	return fmt.Sprintf(" (git:%s)", branch)
}

func tcpReachable(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func servicePortsReachable(sp ServicePorts) bool {
	var addrs []string
	if sp.HTTP > 0 {
		addrs = append(addrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(sp.HTTP)))
	}
	if sp.GRPC > 0 {
		addrs = append(addrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(sp.GRPC)))
	}
	if sp.WS > 0 {
		addrs = append(addrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(sp.WS)))
	}
	if sp.Health > 0 {
		addrs = append(addrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(sp.Health)))
	}
	if len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if !tcpReachable(a) {
			return false
		}
	}
	return true
}

func gitStatusSummary(ctx context.Context, dir string) (branch string, dirty bool) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", false
	}
	branch = strings.TrimSpace(string(out))
	st, err := exec.CommandContext(c, "git", "--no-optional-locks", "-C", dir, "status", "--porcelain").Output()
	if err == nil && len(strings.TrimSpace(string(st))) > 0 {
		dirty = true
	}
	return branch, dirty
}
