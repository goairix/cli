package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

type serviceObservation struct {
	Alias                                              string
	HTTP, GRPC                                         int
	HTTPHost, GRPCHost                                 string
	HTTPRegistry, GRPCRegistry, Outbound, RemoteConfig bool
}

func observations(p Plan) []serviceObservation {
	out := make([]serviceObservation, 0, len(p.Services))
	for _, s := range p.Services {
		o := serviceObservation{Alias: s.Alias, RemoteConfig: s.Binding.ConfigKey != "", HTTPRegistry: s.Binding.HTTP != nil && s.Binding.HTTP.Route != nil && p.Manifest.Gateway != nil && p.Manifest.Gateway.Discovery == "registry", GRPCRegistry: s.Binding.GRPC != nil && s.Binding.GRPC.Register}
		for _, target := range s.Binding.GRPCClients {
			if target.Mode == "discovery" {
				o.Outbound = true
			}
		}
		var config struct {
			Server struct{ HTTP, GRPC struct{ Host string } }
		}
		_ = yaml.Unmarshal(s.Config, &config)
		o.HTTPHost, o.GRPCHost = config.Server.HTTP.Host, config.Server.GRPC.Host
		if s.HTTPEnabled {
			o.HTTP = s.HTTPPort
		}
		if s.GRPCEnabled {
			o.GRPC = s.GRPCPort
		}
		out = append(out, o)
	}
	return out
}

func checkListen(ctx context.Context, probeImage, builder, id, host string, port int) error {
	return checkListenTimeout(ctx, probeImage, builder, id, host, port, 2000)
}

func checkListenTimeout(ctx context.Context, probeImage, builder, id, host string, port, timeoutMs int) error {
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil && host != "localhost" {
		return fmt.Errorf("listener host %q is not a local address", host)
	}
	if probeImage != "" {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		_, err := docker(ctx, "run", "--rm", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
			"--network", "container:"+id, probeImage, "tcp", addr, strconv.Itoa(timeoutMs))
		return err
	}
	_, err := docker(ctx, "run", "--rm", "--read-only", "--network", "container:"+id, builder, "timeout", "2", "bash", "-c", `exec 3<>"/dev/tcp/$1/$2"`, "bash", host, strconv.Itoa(port))
	return err
}

func waitListening(ctx context.Context, probeImage, builder, id string, o serviceObservation) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for _, p := range []struct {
		host string
		port int
	}{{o.HTTPHost, o.HTTP}, {o.GRPCHost, o.GRPC}} {
		if p.port == 0 {
			continue
		}
		for {
			// When using the lightweight helper image, push retries inside the container for 5s
			// to avoid repeatedly spawning Docker containers every 400ms.
			timeoutMs := 2000
			if probeImage != "" {
				timeoutMs = 5000
			}
			if err := checkListenTimeout(ctx, probeImage, builder, id, p.host, p.port, timeoutMs); err == nil {
				break
			}
			a, err := inspectResource(ctx, "container", id)
			if err != nil {
				return err
			}
			if a.State != "running" {
				return fmt.Errorf("service %s container %s is %s; inspect docker logs", o.Alias, id, a.State)
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("service %s TCP port %d: %w", o.Alias, p.port, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	return nil
}

// Stage names are persisted by older versions. Translate only the display copy.
func statusStage(lang locale.Language, stage string) string {
	if stage == "" {
		return lang.Text("not applied", "尚未部署")
	}
	if lang != locale.Chinese {
		return stage
	}
	switch stage {
	case "applied":
		return "已部署"
	case "stopped":
		return "已停止"
	case "preparing deployment":
		return "正在准备部署"
	case "checking runtime configuration":
		return "正在校验运行配置"
	}
	for _, p := range []struct{ prefix, label string }{
		{"dev ", "服务重载未完成："}, {"creating network ", "正在创建网络 "}, {"creating ", "正在创建 "}, {"created ", "已创建 "},
		{"removing ", "正在移除 "}, {"removed ", "已移除 "}, {"withdrawn ", "已注销 "},
	} {
		if name, ok := strings.CutPrefix(stage, p.prefix); ok {
			return p.label + name
		}
	}
	if subject, ok := strings.CutPrefix(stage, "verified "); ok && strings.HasSuffix(subject, " registration") {
		return "已验证注册：" + strings.TrimSuffix(subject, " registration")
	}
	return stage
}

func containerConfigPath(gateway bool) string {
	if gateway {
		return "/etc/gateway/gateway.yaml"
	}
	return "/run/goairix/config.yaml"
}

// Project only the startup settings and bind mount that identify the configuration.
func containerSources(ctx context.Context, id string, gateway bool) map[string]string {
	dest := containerConfigPath(gateway)
	format := `{{range .Config.Env}}{{$name := index (split . "=") 0}}{{if eq $name "CONFIG_CENTER_TYPE" "CONFIG_CENTER_ETCD_KEY" "CONFIG_CENTER_ETCD_ENDPOINTS" "GOAIRIX_CONFIG_STATUS_FILE" "GATEWAY_SERVER_ROUTE_PREFIX" "GATEWAY_DISCOVERY_TYPE"}}{{println (json .)}}{{end}}{{end}}` +
		`{{if eq .State.Status "running"}}{{println (json (print "started=" .State.StartedAt))}}{{end}}` +
		fmt.Sprintf(`{{range .Mounts}}{{if and (eq .Type "bind") (eq .Destination %q)}}{{println (json (print "mount=" .Source))}}{{end}}{{if and .RW (eq .Type "bind") (eq .Destination %q)}}{{println (json (print "status-mount=" .Source))}}{{end}}{{end}}`, dest, configStatusDir)
	raw, err := docker(ctx, "container", "inspect", "--format", format, id)
	values := map[string]string{}
	if err == nil {
		for line := range strings.Lines(raw) {
			var entry string
			if json.Unmarshal([]byte(line), &entry) != nil {
				clear(values)
				break
			}
			name, value, _ := strings.Cut(entry, "=")
			if runtime.GOOS == "windows" && (name == "mount" || name == "status-mount") {
				value = desktopMountSource(value)
			}
			values[name] = value
		}
	}
	return values
}

// Docker Desktop may report a drive bind using the Linux VM's mount point.
func desktopMountSource(source string) string {
	for _, prefix := range []string{"/run/desktop/mnt/host/", "/host_mnt/"} {
		rel, ok := strings.CutPrefix(source, prefix)
		if !ok || len(rel) < 3 || rel[1] != '/' {
			continue
		}
		drive := strings.ToUpper(rel[:1])
		if drive >= "A" && drive <= "Z" {
			return filepath.FromSlash(drive + ":" + rel[1:])
		}
	}
	return filepath.FromSlash(source)
}

func formatContainerSources(values map[string]string, gateway bool, lang locale.Language) string {
	unavailable := lang.Text("unavailable", "无法确认")
	source := unavailable
	mode := values["CONFIG_CENTER_TYPE"]
	switch {
	case mode == "static" || (mode == "" && !gateway && values["CONFIG_CENTER_ETCD_KEY"] == ""):
		if file := values["mount"]; file != "" {
			source = fmt.Sprintf(lang.Text("mounted file %q -> %s", "挂载文件 %q → %s"), file, containerConfigPath(gateway))
		}
	case mode == "etcd":
		if key := values["CONFIG_CENTER_ETCD_KEY"]; key != "" {
			source = fmt.Sprintf(lang.Text("etcd key %q", "etcd 键 %q"), key)
		}
	}
	report := fmt.Sprintf(lang.Text("  startup configuration source: %s\n", "  启动配置来源：%s\n"), source)
	if gateway {
		discovery := unavailable
		switch values["GATEWAY_DISCOVERY_TYPE"] {
		case "static":
			discovery = "static"
		case "etcd":
			discovery = "registry (etcd)"
		}
		report += fmt.Sprintf(lang.Text("  upstream discovery: %s\n", "  上游发现：%s\n"), discovery)
	}
	return report
}

// A report keeps presentation order while independent, read-only probes run concurrently.
type statusReport struct {
	pending strings.Builder
	checks  []statusCheck
}

type statusCheck struct {
	prefix string
	run    func(context.Context) (string, error)
	done   chan struct{}
	text   string
	err    error
}

func (report *statusReport) probe(run func(context.Context) (string, error)) {
	report.checks = append(report.checks, statusCheck{prefix: report.pending.String(), run: run, done: make(chan struct{})})
	report.pending.Reset()
}

func (report *statusReport) write(ctx context.Context, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	jobs := make(chan *statusCheck, len(report.checks))
	for i := range report.checks {
		jobs <- &report.checks[i]
	}
	close(jobs)
	var workers sync.WaitGroup
	// Docker run is relatively expensive; bound simultaneous helper containers across the whole report.
	for range min(4, len(report.checks)) {
		workers.Go(func() {
			for check := range jobs {
				if ctx.Err() != nil {
					return
				}
				check.text, check.err = check.run(ctx)
				close(check.done)
			}
		})
	}
	defer func() {
		cancel()
		workers.Wait()
	}()
	for i := range report.checks {
		check := &report.checks[i]
		if _, err := io.WriteString(out, check.prefix); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-check.done:
		}
		if check.err != nil {
			return check.err
		}
		if _, err := io.WriteString(out, check.text); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := io.WriteString(out, report.pending.String())
	return err
}

func Status(ctx context.Context, root string, lang locale.Language, out io.Writer) error {
	_, err := collectStatus(ctx, root, lang, out)
	return err
}

func collectStatus(ctx context.Context, root string, lang locale.Language, out io.Writer) (statusJSON, error) {
	var snap statusJSON
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	real, err := checkStackDirectory(root)
	if err != nil {
		return snap, err
	}
	project, err := runtimeProject(real)
	if err != nil {
		return snap, err
	}
	r, err := readRuntime(ctx, real, project)
	if err != nil {
		return snap, err
	}
	if err = r.load(); err != nil {
		return snap, err
	}
	observed := make(map[[2]string]actualResource)
	if err = r.checkProject(ctx, observed); err != nil {
		return snap, err
	}
	snap.Project = r.Project
	snap.Stage = r.Stage
	if snap.Stage == "" {
		snap.Stage = "not applied"
	}
	snap.PendingDev = keys(r.PendingDev)
	for _, s := range r.Services {
		snap.Services = append(snap.Services, statusServiceJSON{
			Alias:        s.Alias,
			HTTPPort:     s.HTTP,
			GRPCPort:     s.GRPC,
			HTTPRegistry: s.HTTPRegistry,
			GRPCRegistry: s.GRPCRegistry,
			OutboundGRPC: s.Outbound,
			RemoteConfig: s.RemoteConfig,
		})
	}
	var report statusReport
	stage := statusStage(lang, r.Stage)
	if _, err := fmt.Fprintf(out, lang.Text("Project %s: %s\n", "项目 %s：%s\n"), r.Project, stage); err != nil {
		return snap, err
	}
	for _, alias := range keys(r.PendingDev) {
		fmt.Fprintf(&report.pending, lang.Text("  Pending reload: goairix stack dev %s\n", "  重载待完成：goairix stack dev %s\n"), alias)
	}
	var l imageLock
	if b, e := os.ReadFile(filepath.Join(real, "goairix.stack.lock")); e == nil {
		_ = yaml.Unmarshal(b, &l)
	}
	services := make(map[string]serviceObservation, len(r.Services))
	for _, service := range r.Services {
		services[service.Alias] = service
	}
	runningMembers := make(map[string]string)
	var gatewaySource func(context.Context) map[string]string
	for _, name := range keys(r.Resources) {
		rec := r.Resources[name][0]
		a, seen := observed[[2]string{rec.Kind, name}]
		if !seen {
			a, err = r.owned(ctx, rec.Kind, name)
			if err != nil {
				return snap, err
			}
		}
		rawState := a.State
		state := a.State
		if a.ID == "" {
			rawState = "absent"
			state = lang.Text("absent", "不存在")
		} else if rec.Kind == "network" {
			rawState = "present"
			state = lang.Text("present", "已存在")
		}
		snap.Resources = append(snap.Resources, statusResourceJSON{
			Kind:    rec.Kind,
			Name:    name,
			Service: rec.Service,
			State:   rawState,
			ID:      a.ID,
		})
		fmt.Fprintf(&report.pending, "%s %s: %s (%s)\n", rec.Kind, name, state, a.ID)
		if rec.Kind != "container" {
			continue
		}
		if a.State == "running" && strings.HasPrefix(rec.Service, "etcd-") {
			runningMembers[rec.Service] = a.ID
		}
		alias, manager := strings.CutPrefix(rec.Service, "manager-")
		alias, web := strings.CutSuffix(alias, "-web")
		if _, managed := r.Managed[alias]; manager && web && managed && a.State == "running" {
			report.probe(func(ctx context.Context) (string, error) {
				addr, err := docker(ctx, "container", "port", a.ID, "80/tcp")
				if err != nil {
					return "", err
				}
				return fmt.Sprintf(lang.Text("  etcd-manager %s: http://%s\n", "  etcd 管理端 %s：http://%s\n"), alias, addr), nil
			})
		}
		if service, ok := services[rec.Service]; ok {
			report.serviceChecks(r, service, a, l.Builder, lang)
		} else if rec.Service == "gateway" && a.State == "running" {
			var inspect sync.Once
			var values map[string]string
			gatewaySource = func(ctx context.Context) map[string]string {
				inspect.Do(func() { values = containerSources(ctx, a.ID, true) })
				return values
			}
			report.probe(func(ctx context.Context) (string, error) {
				return r.configStatus(ctx, a.ID, "gateway", gatewaySource(ctx), true, lang), nil
			})
		}
	}
	for _, alias := range keys(r.Managed) {
		report.probe(func(ctx context.Context) (string, error) {
			return r.clusterStatus(ctx, alias, runningMembers, lang)
		})
	}
	if r.Observer.HelperImage != "" {
		for _, name := range keys(r.ObservedManifest.Backends) {
			b := r.ObservedManifest.Backends[name]
			if b.Mode != "external" {
				continue
			}
			readScope, ok := observedEndpointKey(r.ObservedManifest, name)
			for _, ep := range b.Endpoints {
				report.probe(func(ctx context.Context) (string, error) {
					result := lang.Text("unverified (no read scope)", "尚未验证（没有读取权限）")
					if ok {
						binding := readScope
						binding.Root = real
						binding.Runtime = r.Observer
						binding.Backend = b
						binding.Backend.Endpoints = []string{ep}
						binding.BackendName = name
						response, e := VerifyEndpoints(ctx, binding)
						if e != nil {
							result = e.Error()
						} else if len(response) > 0 {
							result = lang.Text("verified cluster ", "已验证集群 ") + response[0].ClusterID
						}
					}
					return fmt.Sprintf(lang.Text("etcd %s endpoint %s: %s\n", "etcd %s 端点 %s：%s\n"), name, ep, result), nil
				})
			}
		}
	}
	var readPrefix sync.Once
	var prefix string
	var known bool
	report.gatewayChecks(r.AppliedManifest, lang, func(ctx context.Context) (string, bool) {
		readPrefix.Do(func() {
			if gatewaySource != nil {
				prefix, known = r.managedGatewayPrefix(ctx, gatewaySource(ctx))
			}
		})
		return prefix, known
	})
	return snap, report.write(ctx, out)
}

func (report *statusReport) serviceChecks(r *runtimeState, s serviceObservation, a actualResource, builder string, lang locale.Language) {
	if a.State == "running" {
		report.probe(func(ctx context.Context) (string, error) {
			return r.configStatus(ctx, a.ID, s.Alias, containerSources(ctx, a.ID, false), false, lang), nil
		})
	}
	for _, p := range []struct {
		name, host string
		port       int
	}{{"HTTP", s.HTTPHost, s.HTTP}, {"gRPC", s.GRPCHost, s.GRPC}} {
		report.probe(func(ctx context.Context) (string, error) {
			state := lang.Text("disabled", "已关闭")
			if p.port > 0 {
				state = lang.Text("unverified", "尚未验证")
				if a.State == "running" && (r.Observer.HelperImage != "" || builder != "") {
					if err := checkListen(ctx, r.Observer.HelperImage, builder, a.ID, p.host, p.port); err == nil {
						state = lang.Text("listening", "正在监听")
					} else {
						state = lang.Text("TCP probe failed", "TCP 探测失败")
					}
				}
			}
			return fmt.Sprintf("  %s: %s\n", p.name, state), nil
		})
	}
	for _, protocol := range []struct {
		key, name string
		enabled   bool
	}{
		{"http", "HTTP", s.HTTPRegistry}, {"grpc", "gRPC", s.GRPCRegistry},
	} {
		report.probe(func(ctx context.Context) (string, error) {
			state := r.registrationStatus(ctx, s, a, protocol.key, protocol.enabled, lang)
			return fmt.Sprintf(lang.Text("  %s registration: %s\n", "  %s 注册：%s\n"), protocol.name, state), nil
		})
	}
	discovery := lang.Text("disabled", "已关闭")
	if s.Outbound {
		discovery = lang.Text("configured (client connection unverified)", "已配置（尚未验证客户端连接）")
	}
	fmt.Fprintf(&report.pending, lang.Text("  outbound gRPC discovery: %s\n  message consumer: unverified\n", "  出站 gRPC 服务发现：%s\n  消息消费者：尚未验证\n"), discovery)
}

func (r *runtimeState) registrationStatus(ctx context.Context, s serviceObservation, a actualResource, proto string, enabled bool, lang locale.Language) string {
	if !enabled {
		return lang.Text("disabled", "已关闭")
	}
	if a.State != "running" {
		return lang.Text("unverified (container not running)", "尚未验证（容器未运行）")
	}
	rows, err := r.registered(ctx, r.ObservedManifest, s, a.ID, proto)
	if err != nil {
		return lang.Text("unverified (", "尚未验证 (") + err.Error() + ")"
	}
	if len(rows) == 0 {
		return lang.Text("absent (registry read)", "注册中心无此实例")
	}
	var parts []string
	for _, row := range rows {
		parts = append(parts, fmt.Sprintf(lang.Text("%s %s lease %x", "%s %s 租约 %x"), row.Instance.Service, row.Instance.Address, row.Instance.Lease))
	}
	return lang.Text("registered (", "已注册 (") + strings.Join(parts, ", ") + ")"
}

func (r *runtimeState) clusterStatus(ctx context.Context, alias string, runningMembers map[string]string, lang locale.Language) (string, error) {
	if r.Stage == "stopped" {
		return fmt.Sprintf(lang.Text("etcd %s: stopped\n", "etcd %s：已停止\n"), alias), nil
	}
	var out strings.Builder
	b, err := os.ReadFile(filepath.Join(r.history, "cluster-"+alias+".json"))
	if err != nil {
		return "", err
	}
	var c clusterRecord
	if err = json.Unmarshal(b, &c); err != nil {
		return "", err
	}
	if c.Phase != "established" {
		return "", nil
	}
	ready, err := c.verifyMembers(ctx, runningMembers)
	if ready {
		fmt.Fprintf(&out, lang.Text("etcd %s: quorum and leader verified (cluster %s, %d/%d endpoints", "etcd %s：已验证多数派和主节点（集群 %s，%d/%d 个端点"), alias, c.ClusterID, len(c.online), len(c.Volumes))
		if len(c.online) < len(c.Volumes) {
			out.WriteString(lang.Text(", degraded", "，已降级"))
		}
		out.WriteString(lang.Text(")\n", "）\n"))
		for _, member := range keys(c.Volumes) {
			state := lang.Text("offline", "离线")
			if slices.Contains(c.online, member) {
				state = lang.Text("verified member ", "已验证成员 ") + c.Members[member]
			}
			fmt.Fprintf(&out, "  %s: %s\n", memberURL(member, 2379), state)
		}
	} else {
		fmt.Fprintf(&out, lang.Text("etcd %s: unavailable (%v)\n", "etcd %s：不可用（%v）\n"), alias, err)
	}
	return out.String(), nil
}

type registrationEvidence struct {
	Protocol string
	Binding  EndpointBinding
	Instance PoolInstance
}

func (r *runtimeState) registered(ctx context.Context, m Manifest, s serviceObservation, actualID string, protocol string) ([]registrationEvidence, error) {
	if r.Observer.HelperImage == "" || m.Registry == nil {
		return nil, errors.New("registration reader unavailable")
	}
	rb := m.Registry.HTTP
	port := s.HTTP
	if protocol == "grpc" {
		rb = m.Registry.GRPC
		port = s.GRPC
	}
	if rb == nil {
		return nil, errors.New("registry binding unavailable")
	}
	ref, err := r.Observer.backend(m, rb.Backend)
	if err != nil {
		return nil, err
	}
	purpose := s.Alias + " " + protocol + " register"
	netName := r.Observer.Network
	if override := r.Observer.Networks[purpose]; override != "" {
		netName = override
	}
	ns := actualID
	if holder := r.Resources[r.Project+"-ns-"+s.Alias]; len(holder) > 0 {
		a, err := r.owned(ctx, "container", r.Project+"-ns-"+s.Alias)
		if err != nil {
			return nil, err
		}
		ns = a.ID
	}
	ips, err := namespaceIPs(ctx, ns)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(ips[netName], strconv.Itoa(port))
	a := rb.ReadAuth
	if a == (Auth{}) {
		a = rb.Auth
	}
	b := EndpointBinding{Root: r.root, BackendName: rb.Backend, Backend: ref, Auth: a, Purpose: purpose, Key: effectivePrefix(protocol, rb.Prefix), Prefix: true, Runtime: r.Observer}
	rows, err := ReadRegistryInstances(ctx, b, protocol)
	if err != nil {
		return nil, err
	}
	var matched []registrationEvidence
	for _, row := range rows {
		if row.Address == addr {
			matched = append(matched, registrationEvidence{protocol, b, row})
		}
	}
	return matched, nil
}

func (r *runtimeState) captureRegistrations(ctx context.Context, m Manifest, s serviceObservation, id string) error {
	if !s.HTTPRegistry && !s.GRPCRegistry {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for _, proto := range []string{"http", "grpc"} {
		if proto == "http" && !s.HTTPRegistry || proto == "grpc" && !s.GRPCRegistry {
			continue
		}
		for {
			records, err := r.registered(ctx, m, s, id, proto)
			if err != nil {
				return err
			}
			if len(records) > 0 {
				r.mu.Lock()
				if r.Leases == nil {
					r.Leases = map[string][]registrationEvidence{}
				}
				keep := []registrationEvidence{}
				for _, v := range r.Leases[s.Alias] {
					if v.Protocol != proto {
						keep = append(keep, v)
					}
				}
				r.Leases[s.Alias] = append(keep, records...)
				saveErr := r.save("verified " + s.Alias + " " + proto + " registration")
				r.mu.Unlock()
				if saveErr != nil {
					return saveErr
				}
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s %s registration: %w", s.Alias, proto, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	return nil
}
func (r *runtimeState) withdraw(ctx context.Context, alias string) error {
	if err := waitStackWithdrawal(ctx, r.root, alias); err != nil {
		return err
	}
	rows := r.Leases[alias]
	if len(rows) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	for _, row := range rows {
		for {
			values, err := ReadRegistryInstances(ctx, row.Binding, row.Protocol)
			if err != nil {
				return err
			}
			active := false
			for _, v := range values {
				if row.Instance.ID == v.ID && row.Instance.Key == v.Key && row.Instance.Lease == v.Lease {
					active = true
					break
				}
			}
			if !active {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s %s lease withdrawal: %w", alias, row.Protocol, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	delete(r.Leases, alias)
	return r.save("withdrawn " + alias)
}

func observedEndpointKey(m Manifest, alias string) (EndpointBinding, bool) {
	if c := m.ConfigCenter; c != nil && c.Backend == alias {
		for _, n := range keys(m.Services) {
			if key := m.Services[n].ConfigKey; key != "" {
				return EndpointBinding{Key: key, Auth: c.Auth, Purpose: n + " config read"}, true
			}
		}
	}
	if g := m.Gateway; g != nil && g.ConfigFrom.Backend == alias {
		return EndpointBinding{Key: g.ConfigFrom.Key, Auth: g.ConfigFrom.Auth, Purpose: gatewayConfigRead}, true
	}
	if r := m.Registry; r != nil {
		for _, proto := range []string{"http", "grpc"} {
			ref := r.HTTP
			if proto == "grpc" {
				ref = r.GRPC
			}
			if ref == nil || ref.Backend != alias {
				continue
			}
			a := ref.ReadAuth
			if a == (Auth{}) {
				a = ref.Auth
			}
			purpose := "registry." + proto
			if proto == "http" && m.Gateway != nil && m.Gateway.Discovery == "registry" {
				purpose = "gateway http discovery"
			}
			return EndpointBinding{Key: effectivePrefix(proto, ref.Prefix), Prefix: true, Auth: a, Purpose: purpose}, true
		}
	}
	return EndpointBinding{}, false
}
