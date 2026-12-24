package stack

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// WorkspacePlan holds the resolved services and optional gateway for a local dev workspace.
type WorkspacePlan struct {
	Manifest Manifest
	Services []ServicePlan
	Gateway  *ServicePlan
}

// ServicePlan describes one resolved service checkout (or gateway) and its capabilities.
type ServicePlan struct {
	Alias             string
	Path              string
	Name              string // app.name from configs/config.yaml
	Module            string
	Adopted           bool
	Components        []string
	Config            []byte // raw configs/config.yaml
	WorkspaceDatabase string // optional shared default DB from infra.postgres.database / infra.mysql.database
	HTTPEnabled       bool
	GRPCEnabled       bool
	WSEnabled         bool
	HealthEnabled     bool
	PendingClone      bool
	Binding           Service
}

// HasComponent reports whether the service includes the named scaffold component.
func (s ServicePlan) HasComponent(name string) bool {
	for _, c := range s.Components {
		if c == name {
			return true
		}
	}
	return false
}

// EffectiveDatabaseDriver returns the configured database driver from configs/config.yaml (default "postgres").
func (s ServicePlan) EffectiveDatabaseDriver() string {
	if doc, err := decodeDocument(s.Config); err == nil {
		if drv, ok := at(doc, "database.driver").(string); ok && strings.TrimSpace(drv) != "" {
			return strings.ToLower(strings.TrimSpace(drv))
		}
	}
	return "postgres"
}

// EffectiveDatabaseName returns the resolved database name for this service:
// 1. explicit services.<alias>.database
// 2. optional workspace-level shared default (infra.postgres.database / infra.mysql.database)
// 3. non-empty database.database in configs/config.yaml
// 4. fallback: alias with hyphens replaced by underscores.
func (s ServicePlan) EffectiveDatabaseName() string {
	if db := strings.TrimSpace(s.Binding.Database); db != "" {
		return db
	}
	if db := strings.TrimSpace(s.WorkspaceDatabase); db != "" {
		return db
	}
	if doc, err := decodeDocument(s.Config); err == nil {
		if db, ok := at(doc, "database.database").(string); ok && strings.TrimSpace(db) != "" {
			return strings.TrimSpace(db)
		}
	}
	return strings.ReplaceAll(s.Alias, "-", "_")
}

// EffectiveMigrationEnabled reports whether database startup migrations are enabled
// for this service after applying any workspace overrideFile.
func (s ServicePlan) EffectiveMigrationEnabled(root string) bool {
	if !s.HasComponent("database") {
		return false
	}
	doc, err := decodeDocument(s.Config)
	if err != nil {
		return true
	}
	if s.Binding.OverrideFile != "" && root != "" {
		if raw, err := os.ReadFile(filepath.Join(root, s.Binding.OverrideFile)); err == nil {
			if over, err := decodeDocument(raw); err == nil {
				_ = overlayConfig(doc, over)
			}
		}
	}
	if !boolSetting(at(doc, "database.enabled"), true) {
		return false
	}
	return boolSetting(at(doc, "database.migration.enabled"), true)
}

// SharedDatabaseMigrationWarning describes multiple workspace services whose startup
// migrations target the same database, risking concurrent gormigrate table contention.
type SharedDatabaseMigrationWarning struct {
	Driver   string   `json:"driver"`
	Database string   `json:"database"`
	Services []string `json:"services"`
}

// Message renders a concise human-readable warning in the requested language.
func (w SharedDatabaseMigrationWarning) Message(lang locale.Language) string {
	list := strings.Join(w.Services, ", ")
	return fmt.Sprintf(lang.Text(
		"services [%s] share %s database %q with startup migrations enabled; concurrent gormigrate writes to the default `migrations` table can collide — disable `database.migration.enabled` on secondary services or use distinct gormigrate TableName values",
		"服务 [%s] 共用 %s 数据库 %q 且均开启了启动迁移；并发写入默认 `migrations` 表可能发生主键冲突或互相跳过迁移——建议仅保留一个服务开启 `database.migration.enabled: true`，或各自配置独立的 gormigrate TableName",
	), list, w.Driver, w.Database)
}

// SharedDatabaseMigrationWarnings detects multiple services targeting the same SQL database
// with startup migrations enabled.
func SharedDatabaseMigrationWarnings(root string, services []ServicePlan) []SharedDatabaseMigrationWarning {
	type key struct{ driver, db string }
	groups := map[key][]string{}
	for _, s := range services {
		if s.PendingClone || !s.EffectiveMigrationEnabled(root) {
			continue
		}
		k := key{driver: s.EffectiveDatabaseDriver(), db: s.EffectiveDatabaseName()}
		groups[k] = append(groups[k], s.Alias)
	}
	var out []SharedDatabaseMigrationWarning
	for k, aliases := range groups {
		if len(aliases) < 2 {
			continue
		}
		slices.Sort(aliases)
		out = append(out, SharedDatabaseMigrationWarning{
			Driver:   k.driver,
			Database: k.db,
			Services: aliases,
		})
	}
	slices.SortFunc(out, func(a, b SharedDatabaseMigrationWarning) int {
		if c := strings.Compare(a.Driver, b.Driver); c != 0 {
			return c
		}
		return strings.Compare(a.Database, b.Database)
	})
	return out
}

// serviceModule derives the default Go module path from goModulePrefix and service name.
func (m Manifest) serviceModule(name string) string {
	prefix, err := NormalizeGoModulePrefix(m.GoModulePrefix)
	if err != nil || prefix == "" {
		return ""
	}
	return prefix + "/" + name
}

// decodeDocument accepts exactly one YAML mapping document.
func decodeDocument(b []byte) (map[string]any, error) {
	var doc map[string]any
	d := yaml.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	var trailing any
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) || doc == nil {
		return nil, errors.New("expected one YAML mapping")
	}
	return doc, nil
}

func at(doc map[string]any, path string) any {
	var v any = doc
	for _, key := range strings.Split(path, ".") {
		m, _ := v.(map[string]any)
		v = m[key]
	}
	return v
}

func put(doc map[string]any, path string, value any) error {
	parts := strings.Split(path, ".")
	for _, key := range parts[:len(parts)-1] {
		if doc[key] == nil {
			doc[key] = map[string]any{}
		}
		next, ok := doc[key].(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %s must be a mapping", path, key)
		}
		doc = next
	}
	doc[parts[len(parts)-1]] = value
	return nil
}

func boolSetting(v any, fallback bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return fallback
}

func resolveService(root, alias string, binding Service, m Manifest) (ServicePlan, error) {
	target, err := canonicalPath(servicePath(root, binding.Path))
	if err != nil {
		return ServicePlan{}, err
	}
	stackRoot, err := canonicalPath(root)
	if err != nil {
		return ServicePlan{}, err
	}
	if _, err := serviceRelativePath(stackRoot, target); err != nil {
		return ServicePlan{}, err
	}
	if err := checkAttachmentAncestors(target, stackRoot); err != nil {
		return ServicePlan{}, err
	}
	dir, err := os.OpenRoot(target)
	if err != nil {
		return ServicePlan{}, err
	}
	defer func() { _ = dir.Close() }()
	p, err := scaffold.ReadProject(dir)
	if err != nil {
		return ServicePlan{}, err
	}
	cfg, err := regularFile(dir, "configs/config.yaml")
	if err != nil {
		return ServicePlan{}, err
	}
	s := ServicePlan{
		Alias:      alias,
		Path:       target,
		Module:     p.Module,
		Adopted:    p.IsAdopted(),
		Components: p.Components,
		Binding:    binding,
	}
	if err := prepareBindings(root, p, cfg, &s, m); err != nil {
		return ServicePlan{}, err
	}
	return s, nil
}

func prepareBindings(root string, p scaffold.Project, cfg []byte, s *ServicePlan, m Manifest) error {
	doc, err := decodeDocument(cfg)
	if err != nil {
		return fmt.Errorf("configs/config.yaml: %w", err)
	}
	name, _ := at(doc, "app.name").(string)
	if strings.TrimSpace(name) == "" {
		return errors.New("configs/config.yaml: app.name is required")
	}
	s.Name = name
	s.Config = cfg
	s.Components = p.Components
	s.WorkspaceDatabase = m.SharedDatabaseName(s.EffectiveDatabaseDriver())
	s.HTTPEnabled = p.Has("http") && boolSetting(at(doc, "server.http.enabled"), true)
	s.GRPCEnabled = p.Has("grpc-server") && boolSetting(at(doc, "server.grpc.enabled"), true)
	s.WSEnabled = p.Has("websocket") && boolSetting(at(doc, "server.websocket.enabled"), true)
	s.HealthEnabled = p.Has("health") && boolSetting(at(doc, "server.health.enabled"), true)

	if s.Binding.Route != nil && !s.HTTPEnabled {
		return locale.Errorf("service %s configures route but HTTP is disabled", "服务 %s 配置了路由但未启用 HTTP", s.Alias)
	}
	if m.GatewayEnabled() && m.Gateway.EffectiveDiscovery() == "registry" && s.Binding.Route != nil && !p.Has("gateway") {
		return locale.Errorf("service %s needs the gateway component for registry discovery", "服务 %s 使用 registry 模式网关时需要 gateway 组件", s.Alias)
	}
	if s.Binding.EffectiveConfigMode() == "etcd" && !p.Has("config-center") {
		return locale.Errorf("service %s sets configMode=etcd but lacks config-center component", "服务 %s 设置了 configMode: etcd 但缺少 config-center 组件", s.Alias)
	}
	if s.Binding.EnvFile != "" {
		if _, err := os.Stat(filepath.Join(root, s.Binding.EnvFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if s.Binding.OverrideFile != "" {
		b, err := os.ReadFile(filepath.Join(root, s.Binding.OverrideFile))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if _, err := decodeDocument(b); err != nil {
				return fmt.Errorf("%s: %w", s.Binding.OverrideFile, err)
			}
		}
	}
	return nil
}

type serviceResolver func(string, string, Service, Manifest) (ServicePlan, error)

// BuildPlan resolves all services and the optional gateway from local disk.
func BuildPlan(root string, m Manifest) (WorkspacePlan, error) {
	return buildWorkspacePlan(root, m, resolveService)
}

// PreviewPlan resolves existing checkouts and marks repo-backed missing ones as PendingClone.
func PreviewPlan(root string, m Manifest) (WorkspacePlan, error) {
	return buildWorkspacePlan(root, m, previewService)
}

func buildWorkspacePlan(root string, m Manifest, resolve serviceResolver) (WorkspacePlan, error) {
	plan := WorkspacePlan{Manifest: m}
	if err := m.Validate(); err != nil {
		return plan, err
	}
	for _, alias := range keys(m.Services) {
		svc, err := resolve(root, alias, m.Services[alias], m)
		if err != nil {
			return plan, locale.Errorf("services.%s: %w", "services.%s：%w", alias, err)
		}
		for _, other := range plan.Services {
			if overlaps(other.Path, svc.Path) || (other.Module != "" && other.Module == svc.Module) || (other.Name != "" && other.Name == svc.Name) {
				return plan, locale.Errorf("service identity conflict between %s and %s", "服务 %s 与 %s 的标识冲突", other.Alias, svc.Alias)
			}
		}
		plan.Services = append(plan.Services, svc)
	}
	if m.GatewayEnabled() {
		gw, err := resolveGateway(root, m.Gateway, plan.Services)
		if err != nil {
			return plan, fmt.Errorf("gateway: %w", err)
		}
		plan.Gateway = gw
	}
	return plan, nil
}

// SynthesizeServiceConfig merges the service's configs/config.yaml, optional overrideFile,
// and local workspace bindings (127.0.0.1 ports, local etcd endpoints, gRPC targets).
// It returns both the full merged YAML (used for local runs or etcd sync) and the bootstrap YAML
// passed via -config to the native process.
func SynthesizeServiceConfig(root string, p WorkspacePlan, s ServicePlan, ports AllocatedPorts) (fullYAML, runtimeYAML []byte, err error) {
	doc, err := decodeDocument(s.Config)
	if err != nil {
		return nil, nil, fmt.Errorf("services.%s configs/config.yaml: %w", s.Alias, err)
	}

	// Apply workspace middleware bindings before overrideFile so per-service overrides always win.
	applyInfraBindings(doc, p.Manifest, s, ports)

	if s.Binding.OverrideFile != "" {
		overridePath := filepath.Join(root, s.Binding.OverrideFile)
		if b, readErr := os.ReadFile(overridePath); readErr == nil {
			over, decErr := decodeDocument(b)
			if decErr != nil {
				return nil, nil, fmt.Errorf("%s: %w", s.Binding.OverrideFile, decErr)
			}
			if err := overlayConfig(doc, over); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", s.Binding.OverrideFile, err)
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return nil, nil, readErr
		}
	}

	sp := ports.Services[s.Alias]
	if s.HTTPEnabled && sp.HTTP > 0 {
		if err := put(doc, "server.http.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.http.port", sp.HTTP); err != nil {
			return nil, nil, err
		}
	}
	if s.GRPCEnabled && sp.GRPC > 0 {
		if err := put(doc, "server.grpc.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.grpc.port", sp.GRPC); err != nil {
			return nil, nil, err
		}
	}
	if s.WSEnabled && sp.WS > 0 {
		if err := put(doc, "server.websocket.host", "127.0.0.1"); err != nil {
			return nil, nil, err
		}
		if err := put(doc, "server.websocket.port", sp.WS); err != nil {
			return nil, nil, err
		}
	}
	if s.HealthEnabled && sp.Health > 0 {
		if err := put(doc, "server.health.port", sp.Health); err != nil {
			return nil, nil, err
		}
	}

	m := p.Manifest
	etcdAddr := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
	if s.HasComponent("gateway") {
		if m.GatewayEnabled() && m.Gateway.EffectiveDiscovery() == "registry" && serviceExposedOnGateway(p, s) {
			_ = put(doc, "gateway.enabled", true)
			_ = put(doc, "gateway.type", "etcd")
			_ = put(doc, "gateway.etcd.endpoints", []string{etcdAddr})
			_ = put(doc, "gateway.etcd.prefix", m.HTTPRegistryPrefix())
			_ = put(doc, "gateway.etcd.username", "")
			_ = put(doc, "gateway.etcd.password", "")
		} else {
			_ = put(doc, "gateway.enabled", false)
		}
	}
	if s.HasComponent("registry") || s.HasComponent("grpc-client") {
		if m.EtcdEnabled() {
			_ = put(doc, "etcd.grpc.addr", etcdAddr)
			_ = put(doc, "etcd.grpc.key_prefix", m.GRPCRegistryPrefix())
			_ = put(doc, "etcd.grpc.username", "")
			_ = put(doc, "etcd.grpc.password", "")
		} else {
			_ = put(doc, "etcd.grpc.enabled", false)
			_ = put(doc, "etcd.grpc.addr", "")
		}
	}
	if len(s.Binding.GRPCClients) > 0 {
		targets, _ := at(doc, "grpc_client.targets").(map[string]any)
		if targets == nil {
			targets = map[string]any{}
		}
		for _, clientKey := range keys(s.Binding.GRPCClients) {
			t := s.Binding.GRPCClients[clientKey]
			entry, _ := targets[clientKey].(map[string]any)
			if entry == nil {
				entry = map[string]any{}
			}
			switch {
			case t.Target != "":
				peerPorts, ok := ports.Services[t.Target]
				if !ok || peerPorts.GRPC == 0 {
					return nil, nil, locale.Errorf("grpcClients.%s target %q has no gRPC port", "grpcClients.%s 目标服务 %q 未启用 gRPC 端口", clientKey, t.Target)
				}
				entry["mode"] = "fixed"
				entry["address"] = fmt.Sprintf("127.0.0.1:%d", peerPorts.GRPC)
				delete(entry, "service_name")
				delete(entry, "endpoint")
			case t.Address != "":
				entry["mode"] = "fixed"
				entry["address"] = t.Address
				delete(entry, "service_name")
				delete(entry, "endpoint")
			case t.ServiceName != "":
				entry["mode"] = "discovery"
				entry["service_name"] = t.ServiceName
				delete(entry, "address")
				delete(entry, "endpoint")
			}
			targets[clientKey] = entry
		}
		if err := put(doc, "grpc_client.targets", targets); err != nil {
			return nil, nil, err
		}
	}

	// Ensure config_center matches local vs etcd mode cleanly.
	if s.HasComponent("config-center") {
		if s.Binding.EffectiveConfigMode() == "etcd" {
			_ = put(doc, "config_center.type", "etcd")
			_ = put(doc, "config_center.etcd.endpoints", []string{etcdAddr})
			_ = put(doc, "config_center.etcd.key", m.ConfigKey(s.Alias))
			_ = put(doc, "config_center.etcd.username", "")
			_ = put(doc, "config_center.etcd.password", "")
		} else {
			_ = put(doc, "config_center.type", "static")
		}
	}

	fullYAML, err = marshalYAML2(doc)
	if err != nil {
		return nil, nil, err
	}
	return fullYAML, fullYAML, nil
}

func applyInfraBindings(doc map[string]any, m Manifest, s ServicePlan, ports AllocatedPorts) {
	if s.HasComponent("database") {
		driver := s.EffectiveDatabaseDriver()
		dbName := s.EffectiveDatabaseName()
		if driver == "postgres" && m.PostgresEnabled() {
			p := m.Infra.Postgres
			_ = put(doc, "database.driver", "postgres")
			_ = put(doc, "database.host", p.EffectiveHost())
			_ = put(doc, "database.port", ports.Postgres)
			_ = put(doc, "database.username", p.EffectiveUsername())
			_ = put(doc, "database.password", p.EffectivePassword())
			_ = put(doc, "database.database", dbName)
		} else if driver == "mysql" && m.MySQLEnabled() {
			my := m.Infra.MySQL
			_ = put(doc, "database.driver", "mysql")
			_ = put(doc, "database.host", my.EffectiveHost())
			_ = put(doc, "database.port", ports.MySQL)
			_ = put(doc, "database.username", my.EffectiveUsername())
			_ = put(doc, "database.password", my.EffectivePassword())
			_ = put(doc, "database.database", dbName)
		}
	}

	if s.HasComponent("redis") && m.RedisEnabled() {
		r := m.Infra.Redis
		for _, section := range []string{"main", "cache", "mq"} {
			if _, ok := at(doc, "redis."+section).(map[string]any); !ok {
				continue
			}
			_ = put(doc, "redis."+section+".mode", "standalone")
			_ = put(doc, "redis."+section+".host", r.EffectiveHost())
			_ = put(doc, "redis."+section+".port", ports.Redis)
			_ = put(doc, "redis."+section+".password", r.Password)
			if kp, _ := at(doc, "redis."+section+".key_prefix").(string); strings.TrimSpace(kp) == "" {
				_ = put(doc, "redis."+section+".key_prefix", s.Alias+":")
			}
		}
	}

	if s.HasComponent("mq") && m.RabbitMQEnabled() {
		drv, _ := at(doc, "message_queue.driver").(string)
		if drv == "" || strings.EqualFold(drv, "amqp") {
			mq := m.Infra.RabbitMQ
			_ = put(doc, "message_queue.driver", "amqp")
			_ = put(doc, "message_queue.amqp.host", mq.EffectiveHost())
			_ = put(doc, "message_queue.amqp.port", ports.RabbitMQ)
			_ = put(doc, "message_queue.amqp.username", mq.EffectiveUsername())
			_ = put(doc, "message_queue.amqp.password", mq.EffectivePassword())
			_ = put(doc, "message_queue.amqp.vhost", mq.EffectiveVHost())
		}
	}

	if s.HasComponent("storage") && m.MinIOEnabled() {
		mi := m.Infra.MinIO
		drv, _ := at(doc, "storage.driver").(string)
		bucket := mi.EffectiveBucket(m.Name)
		switch strings.ToLower(strings.TrimSpace(drv)) {
		case "minio":
			_ = put(doc, "storage.minio.endpoint", fmt.Sprintf("%s:%d", mi.EffectiveHost(), ports.MinIO))
			writeStorageCredentials(doc, "storage.minio", mi.EffectiveAccessKey(), mi.EffectiveSecretKey())
			_ = put(doc, "storage.minio.use_ssl", false)
			_ = put(doc, "storage.minio.ensure_bucket", true)
			if existing, _ := at(doc, "storage.minio.bucket").(string); strings.TrimSpace(existing) == "" {
				_ = put(doc, "storage.minio.bucket", bucket)
			}
		case "s3":
			_ = put(doc, "storage.s3.endpoint", fmt.Sprintf("http://%s:%d", mi.EffectiveHost(), ports.MinIO))
			writeStorageCredentials(doc, "storage.s3", mi.EffectiveAccessKey(), mi.EffectiveSecretKey())
			_ = put(doc, "storage.s3.use_path_style", true)
			if existing, _ := at(doc, "storage.s3.bucket").(string); strings.TrimSpace(existing) == "" {
				_ = put(doc, "storage.s3.bucket", bucket)
			}
		}
	}
}

// writeStorageCredentials populates MinIO/S3 access credentials while preserving legacy
// access_key_id / access_key_secret keys used by earlier goairix/app configs.
func writeStorageCredentials(doc map[string]any, prefix, accessKey, secretKey string) {
	sec, _ := at(doc, prefix).(map[string]any)
	_, hasLegacyAK := sec["access_key_id"]
	_, hasModernAK := sec["access_key"]
	_, hasLegacySK := sec["access_key_secret"]
	_, hasModernSK := sec["access_secret"]

	if hasLegacyAK {
		_ = put(doc, prefix+".access_key_id", accessKey)
	}
	if hasModernAK || !hasLegacyAK {
		_ = put(doc, prefix+".access_key", accessKey)
	}
	if hasLegacySK {
		_ = put(doc, prefix+".access_key_secret", secretKey)
	}
	if hasModernSK || !hasLegacySK {
		_ = put(doc, prefix+".access_secret", secretKey)
	}
}

// ParseEnvFile reads simple KEY=VALUE lines from an optional workspace envFile.
func ParseEnvFile(path string) (map[string]string, error) {
	out := map[string]string{}
	if path == "" {
		return out, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNo)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			if unq, err := strconv.Unquote(v); err == nil {
				v = unq
			} else {
				v = v[1 : len(v)-1]
			}
		}
		if k != "" {
			out[k] = v
		}
	}
	return out, sc.Err()
}
