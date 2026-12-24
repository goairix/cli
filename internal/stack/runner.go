package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const pidsFile = "pids.json"

// ProcessRecord persists metadata about a running host-native workspace process.
type ProcessRecord struct {
	Alias      string       `json:"alias"`
	PID        int          `json:"pid"`
	Binary     string       `json:"binary"`
	WorkDir    string       `json:"work_dir"`
	ConfigPath string       `json:"config_path"`
	LogPath    string       `json:"log_path"`
	Listen     string       `json:"listen,omitempty"`
	Ports      ServicePorts `json:"ports"`
	IsGateway  bool         `json:"is_gateway,omitempty"`
	StartedAt  time.Time    `json:"started_at"`
}

type pidStore struct {
	Processes map[string]ProcessRecord `json:"processes"`
}

var pidStoreMu sync.RWMutex

func loadPIDStore(root string) (*pidStore, error) {
	pidStoreMu.RLock()
	defer pidStoreMu.RUnlock()
	return loadPIDStoreUnlocked(root)
}

func loadPIDStoreUnlocked(root string) (*pidStore, error) {
	store := &pidStore{Processes: map[string]ProcessRecord{}}
	b, err := os.ReadFile(filepath.Join(root, ".goairix", pidsFile))
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, store); err != nil {
		return nil, err
	}
	if store.Processes == nil {
		store.Processes = map[string]ProcessRecord{}
	}
	return store, nil
}

func (s *pidStore) save(root string) error {
	dir := filepath.Join(root, ".goairix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pids-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, pidsFile)
	if err := renamePIDFile(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func renamePIDFile(src, dst string) error {
	attempts := 1
	if runtime.GOOS == "windows" {
		// Retry briefly on NTFS in case a cross-process reader holds a transient handle on dst.
		attempts = 5
	}
	var err error
	for i := range attempts {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return err
}

// replaceBinary moves a newly compiled executable into place. On Windows, NTFS/Defender
// may briefly hold the old .exe image section right after process exit, so retry cleanly.
func replaceBinary(src, dst string) error {
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 20
	}
	var err error
	for i := range attempts {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return err
}

// updatePIDStore serializes read-modify-write updates to .goairix/pids.json across both
// goroutines in the same process and concurrent CLI invocations, then commits via atomic rename.
func updatePIDStore(ctx context.Context, root string, fn func(*pidStore) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	dir := filepath.Join(root, ".goairix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	pidStoreMu.Lock()
	defer pidStoreMu.Unlock()
	return scaffold.WithDirectoryLock(ctx, dir, func(*os.Root) error {
		store, err := loadPIDStoreUnlocked(root)
		if err != nil {
			return err
		}
		if err := fn(store); err != nil {
			return err
		}
		return store.save(root)
	})
}

// UpOptions configures which workspace services stack up should launch.
type UpOptions struct {
	Targets  []string
	Exclude  []string
	AskProxy ProxyPrompt
}

// Up prepares sources, starts optional local etcd/UI, synthesizes configs, and launches host-native services and gateway.
func Up(ctx context.Context, root string, opts UpOptions, lang locale.Language, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	ctx = scaffold.ContextWithGoProxy(ctx, m.GoProxy)
	ctx, plan, cloned, err := prepareServiceSourcesWithProxy(ctx, root, m, opts.AskProxy)
	if err != nil {
		return err
	}
	for _, alias := range cloned {
		writeProgress(out, lang, "Cloned missing repository: %s\n", "已克隆缺失仓库：%s\n", alias)
	}
	if _, _, err := SyncWorkspaceGoWork(root); err != nil {
		return err
	}
	RefreshExistingIDEConfigs(root)
	for _, name := range append(slices.Clone(opts.Targets), opts.Exclude...) {
		if name == "gateway" && m.GatewayEnabled() {
			continue
		}
		if _, ok := m.Services[name]; !ok {
			return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", name)
		}
	}

	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		return err
	}
	if m.HasLocalDockerInfra() {
		var names []string
		if m.EtcdEnabled() {
			names = append(names, fmt.Sprintf("etcd(:%d)", ports.Etcd))
		}
		if m.PostgresLocal() {
			names = append(names, fmt.Sprintf("postgres(:%d)", ports.Postgres))
		}
		if m.MySQLLocal() {
			names = append(names, fmt.Sprintf("mysql(:%d)", ports.MySQL))
		}
		if m.RedisLocal() {
			names = append(names, fmt.Sprintf("redis(:%d)", ports.Redis))
		}
		if m.RabbitMQLocal() {
			names = append(names, fmt.Sprintf("rabbitmq(:%d)", ports.RabbitMQ))
		}
		if m.MinIOLocal() {
			names = append(names, fmt.Sprintf("minio(:%d)", ports.MinIO))
		}
		writeProgress(out, lang, "Starting local infra: %s…\n", "正在启动本地中间件底座：%s…\n", strings.Join(names, ", "))
		if ctx, err = startInfra(ctx, root, m, plan.Services, ports, opts.AskProxy, lang, out); err != nil {
			return err
		}
	} else if _, statErr := os.Stat(composeFilePath(root)); statErr == nil {
		writeProgress(out, lang, "Stopping previously started local infra containers…\n", "正在停止之前启动的本地中间件容器…\n")
		if err := stopInfra(ctx, root, false); err != nil {
			return err
		}
		_ = os.Remove(composeFilePath(root))
	}

	store, err := loadPIDStore(root)
	if err != nil {
		return err
	}

	shouldStart := func(alias string) bool {
		if slices.Contains(opts.Exclude, alias) {
			return false
		}
		if len(opts.Targets) > 0 && !slices.Contains(opts.Targets, alias) {
			return false
		}
		return true
	}

	var sdk string
	ensureSDK := func() (string, error) {
		if sdk != "" {
			return sdk, nil
		}
		var sdkErr error
		ctx, sdk, sdkErr = resolveBuildGoWithProxy(ctx, root, opts.AskProxy)
		return sdk, sdkErr
	}

	// Warn early if multiple services enable startup migrations against the same shared database.
	for _, w := range SharedDatabaseMigrationWarnings(root, plan.Services) {
		_, _ = fmt.Fprintf(out, lang.Text("Warning: %s\n", "警告：%s\n"), w.Message(lang))
	}

	// Synthesize configs for ALL services first (including excluded ones for IDE debugging),
	// then build and start the selected services.
	for _, s := range plan.Services {
		cfgPath, fullYAML, err := writeServiceRuntimeConfig(root, plan, s, ports)
		if err != nil {
			return err
		}
		if s.Binding.EffectiveConfigMode() == "etcd" {
			etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
			if err := syncEtcdConfig(ctx, etcdAddr, m.ConfigKey(s.Alias), fullYAML); err != nil {
				return err
			}
		}
		if !shouldStart(s.Alias) {
			if slices.Contains(opts.Exclude, s.Alias) {
				if rec, ok := store.Processes[s.Alias]; ok && processAlive(rec.PID) {
					stopProcessGroup(rec.PID, 5*time.Second)
					delete(store.Processes, s.Alias)
					_ = updatePIDStore(ctx, root, func(cur *pidStore) error {
						delete(cur.Processes, s.Alias)
						return nil
					})
				}
			}
			continue
		}
		goRoot, err := ensureSDK()
		if err != nil {
			return err
		}
		writeProgress(out, lang, "Building and starting %s…\n", "正在编译并启动服务 %s…\n", s.Alias)
		rec, err := buildAndStartService(ctx, root, goRoot, m, s, cfgPath, ports, store.Processes[s.Alias])
		if err != nil {
			return err
		}
		store.Processes[s.Alias] = rec
		if err := updatePIDStore(ctx, root, func(cur *pidStore) error {
			cur.Processes[s.Alias] = rec
			return nil
		}); err != nil {
			return err
		}
	}

	if m.GatewayEnabled() && plan.Gateway != nil {
		gwCfgPath, gwFullYAML, err := writeGatewayRuntimeConfig(root, plan, ports)
		if err != nil {
			return err
		}
		if m.EffectiveGatewayConfigMode() == "etcd" {
			etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
			if err := syncGatewayEtcdConfig(ctx, etcdAddr, m.GatewayConfigKey(), gwFullYAML); err != nil {
				return err
			}
		}
		if shouldStart("gateway") {
			goRoot, err := ensureSDK()
			if err != nil {
				return err
			}
			writeProgress(out, lang, "Building and starting gateway (%s)…\n", "正在编译并启动托管网关（%s）…\n", m.Gateway.EffectiveListen())
			rec, err := buildAndStartGateway(ctx, root, goRoot, m, *plan.Gateway, gwCfgPath, ports, store.Processes["gateway"])
			if err != nil {
				return err
			}
			store.Processes["gateway"] = rec
			if err := updatePIDStore(ctx, root, func(cur *pidStore) error {
				cur.Processes["gateway"] = rec
				return nil
			}); err != nil {
				return err
			}
		} else if slices.Contains(opts.Exclude, "gateway") {
			if rec, ok := store.Processes["gateway"]; ok && processAlive(rec.PID) {
				stopProcessGroup(rec.PID, 5*time.Second)
				delete(store.Processes, "gateway")
				_ = updatePIDStore(ctx, root, func(cur *pidStore) error {
					delete(cur.Processes, "gateway")
					return nil
				})
			}
		}
	}

	latestStore, err := loadPIDStore(root)
	if err == nil {
		store = latestStore
	}
	writeStartupSummary(root, m, plan, ports, store, lang, out)
	return nil
}

// Restart rebuilds and restarts a single business service or the managed gateway.
// If compilation fails, the existing running process is left untouched.
func Restart(ctx context.Context, root, alias string, lang locale.Language, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	ctx = scaffold.ContextWithGoProxy(ctx, m.GoProxy)
	isGateway := alias == "gateway" && m.GatewayEnabled()
	if !isGateway {
		if _, ok := m.Services[alias]; !ok {
			return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
		}
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		return err
	}
	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		return err
	}
	goRoot, err := resolveBuildGo(ctx, root)
	if err != nil {
		return err
	}
	store, err := loadPIDStore(root)
	if err != nil {
		return err
	}

	if isGateway {
		if plan.Gateway == nil {
			return locale.Errorf("managed gateway is not configured", "未配置托管网关")
		}
		gwCfgPath, gwFullYAML, err := writeGatewayRuntimeConfig(root, plan, ports)
		if err != nil {
			return err
		}
		if m.EffectiveGatewayConfigMode() == "etcd" {
			etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
			if err := syncGatewayEtcdConfig(ctx, etcdAddr, m.GatewayConfigKey(), gwFullYAML); err != nil {
				return err
			}
		}
		writeProgress(out, lang, "Rebuilding and restarting gateway…\n", "正在重新编译并重启托管网关…\n")
		rec, err := buildAndStartGateway(ctx, root, goRoot, m, *plan.Gateway, gwCfgPath, ports, store.Processes["gateway"])
		if err != nil {
			return err
		}
		if err := updatePIDStore(ctx, root, func(cur *pidStore) error {
			cur.Processes["gateway"] = rec
			return nil
		}); err != nil {
			return err
		}
		writeProgress(out, lang, "Restarted gateway (PID %d).\n", "已重启托管网关（PID %d）。\n", rec.PID)
		return nil
	}

	var target ServicePlan
	for _, s := range plan.Services {
		if s.Alias == alias {
			target = s
			break
		}
	}
	cfgPath, fullYAML, err := writeServiceRuntimeConfig(root, plan, target, ports)
	if err != nil {
		return err
	}
	if target.Binding.EffectiveConfigMode() == "etcd" {
		etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
		if err := syncEtcdConfig(ctx, etcdAddr, m.ConfigKey(alias), fullYAML); err != nil {
			return err
		}
	}
	writeProgress(out, lang, "Rebuilding and restarting %s…\n", "正在重新编译并重启服务 %s…\n", alias)
	rec, err := buildAndStartService(ctx, root, goRoot, m, target, cfgPath, ports, store.Processes[alias])
	if err != nil {
		return err
	}
	if err := updatePIDStore(ctx, root, func(cur *pidStore) error {
		cur.Processes[alias] = rec
		return nil
	}); err != nil {
		return err
	}
	writeProgress(out, lang, "Restarted %s (PID %d).\n", "已重启服务 %s（PID %d）。\n", alias, rec.PID)
	return nil
}

// StopService stops a single running service or the managed gateway without affecting other workspace processes.
func StopService(ctx context.Context, root, alias string, lang locale.Language, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	store, err := loadPIDStore(root)
	if err != nil {
		return err
	}
	rec, ok := store.Processes[alias]
	if !ok || !processAlive(rec.PID) {
		_ = updatePIDStore(ctx, root, func(cur *pidStore) error {
			delete(cur.Processes, alias)
			return nil
		})
		writeProgress(out, lang, "%s is already stopped.\n", "%s 已经处于停止状态。\n", alias)
		return nil
	}
	writeProgress(out, lang, "Stopping %s (PID %d)…\n", "正在停止 %s（PID %d）…\n", alias, rec.PID)
	stopProcessGroup(rec.PID, 10*time.Second)
	if err := updatePIDStore(ctx, root, func(cur *pidStore) error {
		delete(cur.Processes, alias)
		return nil
	}); err != nil {
		return err
	}
	writeProgress(out, lang, "Stopped %s.\n", "已停止 %s。\n", alias)
	return nil
}

// Down stops all tracked local processes and optional Docker infra.
// When clean is true, local etcd volumes and .goairix runtime caches are removed.
func Down(ctx context.Context, root string, clean bool, lang locale.Language, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	store, err := loadPIDStore(root)
	if err != nil {
		return err
	}
	// Stop gateway first, then business services.
	var order []string
	if _, ok := store.Processes["gateway"]; ok {
		order = append(order, "gateway")
	}
	for _, alias := range keys(store.Processes) {
		if alias != "gateway" {
			order = append(order, alias)
		}
	}
	for _, alias := range order {
		rec := store.Processes[alias]
		if processAlive(rec.PID) {
			writeProgress(out, lang, "Stopping %s (PID %d)…\n", "正在停止 %s（PID %d）…\n", alias, rec.PID)
			stopProcessGroup(rec.PID, 10*time.Second)
		}
	}
	_ = updatePIDStore(ctx, root, func(cur *pidStore) error {
		for _, alias := range order {
			delete(cur.Processes, alias)
		}
		return nil
	})

	if _, err := os.Stat(composeFilePath(root)); err == nil {
		writeProgress(out, lang, "Stopping local infra containers…\n", "正在停止本地基础设施容器…\n")
		if err := stopInfra(ctx, root, clean); err != nil {
			return err
		}
	}
	if clean {
		for _, rel := range []string{"bin", "run", "logs", "etcd-manager", portsFile, pidsFile, composeFileName} {
			_ = os.RemoveAll(filepath.Join(root, ".goairix", rel))
		}
		writeProgress(out, lang, "Cleaned local workspace runtime state.\n", "已清理本地工作区运行状态与数据。\n")
	} else {
		writeProgress(out, lang, "Workspace stopped.\n", "工作区已停止。\n")
	}
	return nil
}

// ServiceEnv contains everything needed to launch or IDE-debug a single workspace service natively.
type ServiceEnv struct {
	Alias      string            `json:"alias"`
	WorkDir    string            `json:"work_dir"`
	ConfigPath string            `json:"config_path"`
	Args       []string          `json:"args"`
	Ports      ServicePorts      `json:"ports,omitempty"`
	Listen     string            `json:"listen,omitempty"`
	Env        map[string]string `json:"env"`
}

// ResolveServiceEnv synthesizes the runtime config and returns launch arguments/env for IDE debugging.
func ResolveServiceEnv(root, alias string) (ServiceEnv, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return ServiceEnv{}, err
	}
	m, err := Load(root)
	if err != nil {
		return ServiceEnv{}, err
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		return ServiceEnv{}, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		return ServiceEnv{}, err
	}
	if alias == "gateway" && m.GatewayEnabled() && plan.Gateway != nil {
		cfgPath, _, err := writeGatewayRuntimeConfig(root, plan, ports)
		if err != nil {
			return ServiceEnv{}, err
		}
		return ServiceEnv{
			Alias:      "gateway",
			WorkDir:    plan.Gateway.Path,
			ConfigPath: cfgPath,
			Args:       []string{"-config", cfgPath},
			Listen:     m.Gateway.EffectiveListen(),
			Env:        gatewayProcessEnv(root, m, ports),
		}, nil
	}
	for _, s := range plan.Services {
		if s.Alias != alias {
			continue
		}
		cfgPath, _, err := writeServiceRuntimeConfig(root, plan, s, ports)
		if err != nil {
			return ServiceEnv{}, err
		}
		env, err := loadServiceEnvMap(root, m, s, ports)
		if err != nil {
			return ServiceEnv{}, err
		}
		return ServiceEnv{
			Alias:      alias,
			WorkDir:    s.Path,
			ConfigPath: cfgPath,
			Args:       []string{"-config", cfgPath},
			Ports:      ports.Services[alias],
			Env:        env,
		}, nil
	}
	return ServiceEnv{}, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
}

func gatewayProcessEnv(root string, m Manifest, ports AllocatedPorts) map[string]string {
	env := map[string]string{
		"GOWORK":                ResolveStackGoWork(root),
		"GATEWAY_SERVER_LISTEN": m.Gateway.EffectiveListen(),
	}
	if m.GoProxy != "" {
		env["GOPROXY"] = m.GoProxy
	}
	if m.Gateway.EffectiveDiscovery() == "registry" {
		env["GATEWAY_DISCOVERY_TYPE"] = "etcd"
	} else {
		env["GATEWAY_DISCOVERY_TYPE"] = "static"
	}
	// Explicitly pin CONFIG_CENTER_* so any local gateway/.env file cannot hijack workspace routing or etcd keys.
	if m.EffectiveGatewayConfigMode() == "etcd" {
		env["CONFIG_CENTER_TYPE"] = "etcd"
		env["CONFIG_CENTER_ETCD_ENDPOINTS"] = fmt.Sprintf("http://127.0.0.1:%d", ports.Etcd)
		env["CONFIG_CENTER_ETCD_KEY"] = m.GatewayConfigKey()
		env["CONFIG_CENTER_ETCD_USERNAME"] = ""
		env["CONFIG_CENTER_ETCD_PASSWORD"] = ""
	} else {
		env["CONFIG_CENTER_TYPE"] = "static"
	}
	return env
}

func loadServiceEnvMap(root string, m Manifest, s ServicePlan, ports AllocatedPorts) (map[string]string, error) {
	env := map[string]string{"GOWORK": ResolveServiceStackGoWork(root, s.Binding)}
	if m.GoProxy != "" {
		env["GOPROXY"] = m.GoProxy
	}
	if s.Binding.EnvFile != "" {
		parsed, err := ParseEnvFile(filepath.Join(root, s.Binding.EnvFile))
		if err != nil {
			return nil, err
		}
		for k, v := range parsed {
			env[k] = v
		}
	}
	// Pin workspace-owned ports and config_center settings so a stale service .env cannot override them.
	sp := ports.Services[s.Alias]
	if sp.HTTP > 0 {
		env["SERVER_HTTP_HOST"] = "127.0.0.1"
		env["SERVER_HTTP_PORT"] = strconv.Itoa(sp.HTTP)
	}
	if sp.GRPC > 0 {
		env["SERVER_GRPC_HOST"] = "127.0.0.1"
		env["SERVER_GRPC_PORT"] = strconv.Itoa(sp.GRPC)
	}
	if sp.WS > 0 {
		env["SERVER_WEBSOCKET_HOST"] = "127.0.0.1"
		env["SERVER_WEBSOCKET_PORT"] = strconv.Itoa(sp.WS)
	}
	if sp.Health > 0 {
		env["SERVER_HEALTH_PORT"] = strconv.Itoa(sp.Health)
	}
	if s.HasComponent("config-center") {
		if s.Binding.EffectiveConfigMode() == "etcd" {
			env["CONFIG_CENTER_TYPE"] = "etcd"
			env["CONFIG_CENTER_ETCD_ENDPOINTS"] = fmt.Sprintf("http://127.0.0.1:%d", ports.Etcd)
			env["CONFIG_CENTER_ETCD_KEY"] = m.ConfigKey(s.Alias)
			env["CONFIG_CENTER_ETCD_USERNAME"] = ""
			env["CONFIG_CENTER_ETCD_PASSWORD"] = ""
		} else {
			env["CONFIG_CENTER_TYPE"] = "static"
		}
	}
	return env, nil
}

func writeServiceRuntimeConfig(root string, plan WorkspacePlan, s ServicePlan, ports AllocatedPorts) (string, []byte, error) {
	fullYAML, runtimeYAML, err := SynthesizeServiceConfig(root, plan, s, ports)
	if err != nil {
		return "", nil, err
	}
	runDir := filepath.Join(root, ".goairix", "run")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		return "", nil, err
	}
	cfgPath := filepath.Join(runDir, s.Alias+".yaml")
	if err := os.WriteFile(cfgPath, runtimeYAML, 0600); err != nil {
		return "", nil, err
	}
	return cfgPath, fullYAML, nil
}

func writeGatewayRuntimeConfig(root string, plan WorkspacePlan, ports AllocatedPorts) (string, []byte, error) {
	fullYAML, runtimeYAML, err := SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		return "", nil, err
	}
	runDir := filepath.Join(root, ".goairix", "run")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		return "", nil, err
	}
	cfgPath := filepath.Join(runDir, "gateway.yaml")
	if err := os.WriteFile(cfgPath, runtimeYAML, 0600); err != nil {
		return "", nil, err
	}
	return cfgPath, fullYAML, nil
}

func resolveBuildGo(ctx context.Context, root string) (string, error) {
	_, sdk, err := resolveBuildGoWithProxy(ctx, root, nil)
	return sdk, err
}

func resolveBuildGoWithProxy(ctx context.Context, root string, askProxy ProxyPrompt) (context.Context, string, error) {
	targetVer := WorkspaceTargetGoVersion(root)
	platform := runtime.GOOS + "-" + runtime.GOARCH
	if cfg, ok, err := LoadWorkspaceGoConfig(root); err == nil && ok {
		switch cfg.Mode {
		case GoModeLocal:
			if hasGoBinary(cfg.GoRoot) {
				if sdk, inspectErr := InspectGoSDK(ctx, cfg.GoRoot); inspectErr == nil && version.Compare(sdk.Version, targetVer) >= 0 {
					return ctx, cfg.GoRoot, nil
				}
			}
		case GoModeStack:
			return stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
		case GoModeSystem:
			if installed := DiscoverLocalGo(ctx, root, targetVer); len(installed) > 0 {
				return ctx, installed[0].Root, nil
			}
		}
	}
	privateRoot := filepath.Join(root, ".go", targetVer+"."+platform)
	if hasGoBinary(privateRoot) {
		return ctx, privateRoot, nil
	}
	if installed := DiscoverLocalGo(ctx, root, targetVer); len(installed) > 0 {
		return ctx, installed[0].Root, nil
	}
	return stackGoVersionWithProxy(ctx, root, targetVer, nil, askProxy)
}

func buildGoBinaryWithWork(ctx context.Context, goRoot, goWork, workDir, pkg, outPath string) error {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	goBin := filepath.Join(goRoot, "bin", "go"+exe)
	if err := os.MkdirAll(filepath.Dir(outPath), 0700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, goBin, "build", "-o", outPath, pkg)
	cmd.Dir = workDir
	cmd.Env = scaffold.ApplyGoProxyEnv(ctx, scaffold.ApplyContextProxyEnv(ctx, buildSDKEnvWithGoWork(goRoot, goWork)))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build %s in %s: %w\n%s", pkg, workDir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func buildSDKEnvWithGoWork(goRoot, goWork string) []string {
	if goWork == "" {
		goWork = "off"
	}
	var env []string
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(k) {
		case "GOROOT", "GOWORK", "GOTOOLCHAIN":
			continue
		case "PATH":
			env = append(env, "PATH="+filepath.Join(goRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		default:
			env = append(env, entry)
		}
	}
	env = append(env, "GOROOT="+goRoot, "GOWORK="+goWork, "GOTOOLCHAIN=local")
	return env
}

func buildAndStartService(ctx context.Context, root, goRoot string, m Manifest, s ServicePlan, cfgPath string, allPorts AllocatedPorts, prev ProcessRecord) (ProcessRecord, error) {
	ports := allPorts.Services[s.Alias]
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	binPath := filepath.Join(root, ".goairix", "bin", s.Alias+exe)
	stagePath := binPath + ".new"
	if err := buildGoBinaryWithWork(ctx, goRoot, ResolveServiceStackGoWork(root, s.Binding), s.Path, ".", stagePath); err != nil {
		_ = os.Remove(stagePath)
		return ProcessRecord{}, err
	}
	if prev.PID > 0 && processAlive(prev.PID) {
		stopProcessGroup(prev.PID, 10*time.Second)
	}
	if err := replaceBinary(stagePath, binPath); err != nil {
		_ = os.Remove(stagePath)
		return ProcessRecord{}, err
	}
	envMap, err := loadServiceEnvMap(root, m, s, allPorts)
	if err != nil {
		return ProcessRecord{}, err
	}
	logPath := filepath.Join(root, ".goairix", "logs", s.Alias+".log")
	pid, err := launchNativeProcess(binPath, s.Path, []string{"-config", cfgPath}, envMap, logPath)
	if err != nil {
		return ProcessRecord{}, err
	}
	var checkAddrs []string
	if ports.HTTP > 0 {
		checkAddrs = append(checkAddrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(ports.HTTP)))
	}
	if ports.GRPC > 0 {
		checkAddrs = append(checkAddrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(ports.GRPC)))
	}
	if ports.WS > 0 {
		checkAddrs = append(checkAddrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(ports.WS)))
	}
	if ports.Health > 0 {
		checkAddrs = append(checkAddrs, net.JoinHostPort("127.0.0.1", strconv.Itoa(ports.Health)))
	}
	if err := waitLocalProcessReady(ctx, pid, checkAddrs, logPath); err != nil {
		stopProcessGroup(pid, 5*time.Second)
		return ProcessRecord{}, fmt.Errorf("service %s failed to start: %w", s.Alias, err)
	}
	return ProcessRecord{
		Alias:      s.Alias,
		PID:        pid,
		Binary:     binPath,
		WorkDir:    s.Path,
		ConfigPath: cfgPath,
		LogPath:    logPath,
		Ports:      ports,
		StartedAt:  time.Now().UTC(),
	}, nil
}

func buildAndStartGateway(ctx context.Context, root, goRoot string, m Manifest, gw ServicePlan, cfgPath string, ports AllocatedPorts, prev ProcessRecord) (ProcessRecord, error) {
	listen := m.Gateway.EffectiveListen()
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	binPath := filepath.Join(root, ".goairix", "bin", "gateway"+exe)
	stagePath := binPath + ".new"
	if err := buildGoBinaryWithWork(ctx, goRoot, ResolveStackGoWork(root), gw.Path, "./cmd/gateway", stagePath); err != nil {
		_ = os.Remove(stagePath)
		return ProcessRecord{}, err
	}
	if prev.PID > 0 && processAlive(prev.PID) {
		stopProcessGroup(prev.PID, 10*time.Second)
	}
	if err := replaceBinary(stagePath, binPath); err != nil {
		_ = os.Remove(stagePath)
		return ProcessRecord{}, err
	}
	logPath := filepath.Join(root, ".goairix", "logs", "gateway.log")
	pid, err := launchNativeProcess(binPath, gw.Path, []string{"-config", cfgPath}, gatewayProcessEnv(root, m, ports), logPath)
	if err != nil {
		return ProcessRecord{}, err
	}
	if err := waitLocalProcessReady(ctx, pid, []string{listen}, logPath); err != nil {
		stopProcessGroup(pid, 5*time.Second)
		return ProcessRecord{}, fmt.Errorf("gateway failed to start: %w", err)
	}
	return ProcessRecord{
		Alias:      "gateway",
		PID:        pid,
		Binary:     binPath,
		WorkDir:    gw.Path,
		ConfigPath: cfgPath,
		LogPath:    logPath,
		Listen:     listen,
		IsGateway:  true,
		StartedAt:  time.Now().UTC(),
	}, nil
}

func mergeProcessEnv(base []string, overrides map[string]string) []string {
	index := make(map[string]int, len(base))
	out := make([]string, 0, len(base)+len(overrides))
	keyNorm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		nk := keyNorm(k)
		if idx, exists := index[nk]; exists {
			out[idx] = entry
		} else {
			index[nk] = len(out)
			out = append(out, entry)
		}
	}
	for _, k := range keys(overrides) {
		entry := k + "=" + overrides[k]
		nk := keyNorm(k)
		if idx, exists := index[nk]; exists {
			out[idx] = entry
		} else {
			index[nk] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func launchNativeProcess(binPath, workDir string, args []string, extraEnv map[string]string, logPath string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return 0, err
	}
	defer func() { _ = logFile.Close() }()
	_, _ = fmt.Fprintf(logFile, "\n--- goairix start %s ---\n", time.Now().Format(time.RFC3339))

	cmd := exec.Command(binPath, args...)
	cmd.Dir = workDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = mergeProcessEnv(os.Environ(), extraEnv)
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	// Reap the child if it exits while this CLI process is still alive (e.g. in tests or watch mode);
	// if the CLI exits first, the detached process group continues running normally.
	go func() { _ = cmd.Wait() }()
	return pid, nil
}

func waitLocalProcessReady(ctx context.Context, pid int, addrs []string, logPath string) error {
	if len(addrs) == 0 {
		time.Sleep(300 * time.Millisecond)
		if !processAlive(pid) {
			return fmt.Errorf("process exited immediately (see %s)", logPath)
		}
		return nil
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !processAlive(pid) {
			return fmt.Errorf("process exited before listening (see %s):\n%s", logPath, tailSnippet(logPath, 20))
		}
		allUp := true
		for _, addr := range addrs {
			conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
			if err != nil {
				allUp = false
				break
			}
			_ = conn.Close()
		}
		if allUp {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for %s (see %s)", strings.Join(addrs, ", "), logPath)
}

func tailSnippet(path string, maxLines int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func writeProgress(out io.Writer, lang locale.Language, en, zh string, args ...any) {
	if out == nil {
		return
	}
	_, _ = fmt.Fprintf(out, lang.Text(en, zh), args...)
}
