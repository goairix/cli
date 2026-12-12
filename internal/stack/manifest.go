// Package stack manages a local multi-service development workspace independently of its service repositories.
package stack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/module"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

const (
	ManifestFile         = "goairix.stack.yaml"
	CurrentSchemaVersion = 2
	DefaultGatewayListen = "127.0.0.1:8080"
)

// Manifest describes a local multi-service development workspace.
type Manifest struct {
	SchemaVersion  int                `yaml:"schemaVersion"`
	Name           string             `yaml:"name"`
	GoModulePrefix string             `yaml:"goModulePrefix,omitempty"`
	GoProxy        string             `yaml:"goProxy,omitempty"`
	Infra          *Infra             `yaml:"infra,omitempty"`
	Gateway        *Gateway           `yaml:"gateway,omitempty"`
	Services       map[string]Service `yaml:"services,omitempty"`
}

// Infra declares optional local development infrastructure (single-node etcd and optional UI).
type Infra struct {
	Etcd *EtcdInfra `yaml:"etcd,omitempty"`
}

// EtcdInfra configures the optional local single-node etcd container and its optional etcd-manager UI.
type EtcdInfra struct {
	Enabled   bool          `yaml:"enabled"`
	Port      int           `yaml:"port,omitempty"`
	UI        bool          `yaml:"ui,omitempty"`
	UIPort    int           `yaml:"uiPort,omitempty"`
	UIImages  *EtcdUIImages `yaml:"uiImages,omitempty"`
	KeyPrefix string        `yaml:"keyPrefix,omitempty"`
}

// EtcdUIImages optionally specifies prebuilt images for etcd-manager backend and frontend.
// Any omitted role falls back to building from the official github.com/goairix/etcd-manager repository.
type EtcdUIImages struct {
	Backend  string `yaml:"backend,omitempty"`
	Frontend string `yaml:"frontend,omitempty"`
}

// Gateway configures the optional host-native local HTTP gateway.
type Gateway struct {
	Enabled    bool   `yaml:"enabled"`
	Path       string `yaml:"path,omitempty"`
	Repo       string `yaml:"repo,omitempty"`
	Branch     string `yaml:"branch,omitempty"`
	Listen     string `yaml:"listen,omitempty"`
	Discovery  string `yaml:"discovery,omitempty"`
	ConfigMode string `yaml:"configMode,omitempty"` // "" (auto: etcd if infra.etcd enabled, else local) | local | etcd
}

// Service binds one local Goairix service repository into the workspace.
type Service struct {
	Path         string                `yaml:"path"`
	Repo         string                `yaml:"repo,omitempty"`
	Branch       string                `yaml:"branch,omitempty"`
	Route        *Route                `yaml:"route,omitempty"`
	Ports        *ServicePorts         `yaml:"ports,omitempty"`
	ConfigMode   string                `yaml:"configMode,omitempty"`
	EnvFile      string                `yaml:"envFile,omitempty"`
	OverrideFile string                `yaml:"overrideFile,omitempty"`
	GRPCClients  map[string]GRPCTarget `yaml:"grpcClients,omitempty"`
}

// Route maps a gateway HTTP prefix to a service.
// It supports both YAML scalar shorthand ("/api/order", stripPrefix=true) and full mapping form.
type Route struct {
	Prefix      string `yaml:"prefix"`
	StripPrefix bool   `yaml:"stripPrefix"`
}

// UnmarshalYAML accepts either a plain route prefix string or a full Route mapping.
func (r *Route) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		var prefix string
		if err := value.Decode(&prefix); err != nil {
			return err
		}
		r.Prefix = prefix
		r.StripPrefix = true
		return nil
	}
	var decoded struct {
		Prefix      string `yaml:"prefix"`
		StripPrefix *bool  `yaml:"stripPrefix"`
	}
	if err := value.Decode(&decoded); err != nil {
		return err
	}
	r.Prefix = decoded.Prefix
	if decoded.StripPrefix == nil {
		r.StripPrefix = true
	} else {
		r.StripPrefix = *decoded.StripPrefix
	}
	return nil
}

// MarshalYAML emits the concise scalar form when stripPrefix uses the default (true).
func (r Route) MarshalYAML() (any, error) {
	if r.StripPrefix {
		return r.Prefix, nil
	}
	type plain Route
	return plain(r), nil
}

// ServicePorts optionally pins host loopback ports for a service. Omitted/zero fields are auto-allocated.
type ServicePorts struct {
	HTTP   int `yaml:"http,omitempty" json:"http,omitempty"`
	GRPC   int `yaml:"grpc,omitempty" json:"grpc,omitempty"`
	WS     int `yaml:"ws,omitempty" json:"ws,omitempty"`
	Health int `yaml:"health,omitempty" json:"health,omitempty"`
}

// GRPCTarget points a gRPC client key at another workspace service, a fixed address, or a discovered service name.
type GRPCTarget struct {
	Target      string `yaml:"target,omitempty"`
	Address     string `yaml:"address,omitempty"`
	ServiceName string `yaml:"serviceName,omitempty"`
}

var stackName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func validName(s string) bool { return len(s) <= 63 && stackName.MatchString(s) }

// EtcdEnabled reports whether local single-node etcd is enabled.
func (m Manifest) EtcdEnabled() bool {
	return m.Infra != nil && m.Infra.Etcd != nil && m.Infra.Etcd.Enabled
}

// EtcdUIEnabled reports whether the optional local etcd-manager UI is enabled.
func (m Manifest) EtcdUIEnabled() bool {
	return m.EtcdEnabled() && m.Infra.Etcd.UI
}

// GatewayEnabled reports whether the local host-native gateway is enabled.
func (m Manifest) GatewayEnabled() bool {
	return m.Gateway != nil && m.Gateway.Enabled
}

// EffectiveKeyPrefix returns the normalized etcd key root prefix (default "/<name>").
func (m Manifest) EffectiveKeyPrefix() string {
	if m.Infra != nil && m.Infra.Etcd != nil && strings.TrimSpace(m.Infra.Etcd.KeyPrefix) != "" {
		return strings.TrimRight(strings.TrimSpace(m.Infra.Etcd.KeyPrefix), "/")
	}
	return "/" + m.Name
}

// ConfigKey returns the default etcd configuration key for a service alias.
func (m Manifest) ConfigKey(alias string) string {
	return m.EffectiveKeyPrefix() + "/config/" + alias
}

// GatewayConfigKey returns the etcd configuration key for the managed gateway.
func (m Manifest) GatewayConfigKey() string {
	return m.EffectiveKeyPrefix() + "/config/gateway.yaml"
}

// EffectiveGatewayConfigMode returns "etcd" or "local" for the managed gateway.
// When omitted, it defaults to "etcd" if infra.etcd is enabled, otherwise "local".
func (m Manifest) EffectiveGatewayConfigMode() string {
	if m.Gateway != nil && strings.TrimSpace(m.Gateway.ConfigMode) != "" {
		return strings.TrimSpace(m.Gateway.ConfigMode)
	}
	if m.EtcdEnabled() {
		return "etcd"
	}
	return "local"
}

// HTTPRegistryPrefix returns the etcd HTTP registry prefix for the workspace.
func (m Manifest) HTTPRegistryPrefix() string {
	return m.EffectiveKeyPrefix() + "/http/"
}

// GRPCRegistryPrefix returns the etcd gRPC registry prefix for the workspace.
func (m Manifest) GRPCRegistryPrefix() string {
	return m.EffectiveKeyPrefix() + "/grpc/"
}

// EffectiveListen returns the gateway listen address (default 127.0.0.1:8080).
func (g *Gateway) EffectiveListen() string {
	if g == nil || strings.TrimSpace(g.Listen) == "" {
		return DefaultGatewayListen
	}
	return strings.TrimSpace(g.Listen)
}

// EffectiveDiscovery returns "static" or "registry".
func (g *Gateway) EffectiveDiscovery() string {
	if g == nil || strings.TrimSpace(g.Discovery) == "" {
		return "static"
	}
	return strings.TrimSpace(g.Discovery)
}

// EffectiveConfigMode returns "local" or "etcd".
func (s Service) EffectiveConfigMode() string {
	if strings.TrimSpace(s.ConfigMode) == "" {
		return "local"
	}
	return strings.TrimSpace(s.ConfigMode)
}

// Load reads and validates goairix.stack.yaml from root.
func Load(root string) (Manifest, error) {
	if _, err := checkStackDirectory(root); err != nil {
		return Manifest{}, err
	}
	b, err := os.ReadFile(filepath.Join(root, ManifestFile))
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(b)
}

// ParseManifest decodes and validates a raw YAML manifest, giving a migration error for v1 manifests.
func ParseManifest(b []byte) (Manifest, error) {
	var probe struct {
		SchemaVersion int            `yaml:"schemaVersion"`
		Backends      map[string]any `yaml:"backends"`
		ConfigCenter  any            `yaml:"configCenter"`
		Registry      any            `yaml:"registry"`
		Network       any            `yaml:"network"`
	}
	if err := yaml.Unmarshal(b, &probe); err == nil {
		if probe.SchemaVersion == 1 || probe.Backends != nil || probe.ConfigCenter != nil || probe.Registry != nil || probe.Network != nil {
			return Manifest{}, locale.Errorf(
				"goairix.stack.yaml uses legacy schemaVersion 1 (Docker deployment format); migrate to schemaVersion 2 local dev workspace format (replace backends/configCenter/registry with infra.etcd, gateway.mode with gateway.enabled, and services.*.http.route with services.*.route)",
				"goairix.stack.yaml 使用旧版 schemaVersion: 1（Docker 部署格式），请迁移到新版 schemaVersion: 2 本地开发工作区格式（将 backends/configCenter/registry 简化为 infra.etcd，gateway.mode 改为 gateway.enabled，services.*.http.route 改为 services.*.route）",
			)
		}
	}
	var m Manifest
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&m); err != nil {
		return Manifest{}, err
	}
	var trailing any
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Manifest{}, locale.Errorf("manifest must contain one YAML document", "stack 清单只能包含一个 YAML 文档")
	}
	return m, m.Validate()
}

// Validate checks workspace schema, ports, gateway, etcd, and service bindings.
func (m Manifest) Validate() error {
	if m.SchemaVersion != CurrentSchemaVersion {
		return locale.Errorf("unsupported schemaVersion %d (expected %d)", "不支持的 schemaVersion %d（需要 %d）", m.SchemaVersion, CurrentSchemaVersion)
	}
	if !validName(m.Name) {
		return locale.Errorf("invalid stack name %q (use lowercase letters, digits and hyphens)", "stack 名称 %q 无效（请使用小写字母、数字和短横线）", m.Name)
	}
	if _, err := NormalizeGoModulePrefix(m.GoModulePrefix); err != nil {
		return err
	}
	if _, err := NormalizeGoProxy(m.GoProxy); err != nil {
		return err
	}
	usedPorts := map[int]string{}
	reservePort := func(port int, owner string) error {
		if port == 0 {
			return nil
		}
		if port < 1 || port > 65535 {
			return locale.Errorf("%s: invalid port %d", "%s：端口 %d 无效", owner, port)
		}
		if prev, ok := usedPorts[port]; ok {
			return locale.Errorf("port %d conflicts between %s and %s", "端口 %d 在 %s 与 %s 之间冲突", port, prev, owner)
		}
		usedPorts[port] = owner
		return nil
	}
	if m.Infra != nil && m.Infra.Etcd != nil {
		e := m.Infra.Etcd
		if e.UI && !e.Enabled {
			return locale.Errorf("infra.etcd.ui requires infra.etcd.enabled: true", "启用 infra.etcd.ui 前必须开启 infra.etcd.enabled: true")
		}
		if e.UIImages != nil {
			backend := strings.TrimSpace(e.UIImages.Backend)
			frontend := strings.TrimSpace(e.UIImages.Frontend)
			if (backend != "" || frontend != "") && !e.UI {
				return locale.Errorf("infra.etcd.uiImages requires infra.etcd.ui: true", "配置 infra.etcd.uiImages 前必须开启 infra.etcd.ui: true")
			}
			for field, img := range map[string]string{"backend": backend, "frontend": frontend} {
				if img != "" && strings.ContainsAny(img, " \t\r\n") {
					return locale.Errorf("infra.etcd.uiImages.%s %q must not contain whitespace", "infra.etcd.uiImages.%s %q 不能包含空白字符", field, img)
				}
			}
		}
		if e.KeyPrefix != "" && (!strings.HasPrefix(e.KeyPrefix, "/") || strings.ContainsAny(e.KeyPrefix, " \t\r\n")) {
			return locale.Errorf("infra.etcd.keyPrefix %q must start with / and contain no whitespace", "infra.etcd.keyPrefix %q 必须以 / 开头且不能包含空白字符", e.KeyPrefix)
		}
		if e.Enabled {
			if err := reservePort(e.Port, "infra.etcd.port"); err != nil {
				return err
			}
			if e.UI {
				if err := reservePort(e.UIPort, "infra.etcd.uiPort"); err != nil {
					return err
				}
			}
		}
	}
	if m.Gateway != nil && m.Gateway.Enabled {
		listen := m.Gateway.EffectiveListen()
		host, portStr, err := net.SplitHostPort(listen)
		if err != nil || host == "" {
			return locale.Errorf("gateway.listen %q must be host:port", "gateway.listen %q 必须是 主机:端口 格式", listen)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return locale.Errorf("gateway.listen %q has invalid port", "gateway.listen %q 端口无效", listen)
		}
		if err := reservePort(port, "gateway.listen"); err != nil {
			return err
		}
		switch m.Gateway.EffectiveDiscovery() {
		case "static":
		case "registry":
			if !m.EtcdEnabled() {
				return locale.Errorf("gateway.discovery=registry requires infra.etcd.enabled: true", "gateway.discovery 为 registry 时必须开启 infra.etcd.enabled: true")
			}
		default:
			return locale.Errorf("gateway.discovery must be static or registry", "gateway.discovery 必须为 static 或 registry")
		}
		switch strings.TrimSpace(m.Gateway.ConfigMode) {
		case "", "local":
		case "etcd":
			if !m.EtcdEnabled() {
				return locale.Errorf("gateway.configMode=etcd requires infra.etcd.enabled: true", "gateway.configMode 为 etcd 时必须开启 infra.etcd.enabled: true")
			}
		default:
			return locale.Errorf("gateway.configMode must be local or etcd", "gateway.configMode 必须为 local 或 etcd")
		}
		if err := (Service{Repo: m.Gateway.Repo, Branch: m.Gateway.Branch}).ValidateSource(); err != nil {
			return locale.Errorf("gateway: %w", "gateway：%w", err)
		}
	}
	seenRoutes := map[string]string{}
	for _, alias := range keys(m.Services) {
		if !validName(alias) || alias == "gateway" || alias == "etcd" || alias == "etcd-manager" {
			return locale.Errorf("invalid service alias %q", "服务别名 %q 无效", alias)
		}
		s := m.Services[alias]
		if strings.TrimSpace(s.Path) == "" {
			return locale.Errorf("services.%s.path is required", "services.%s.path 不能为空", alias)
		}
		if err := s.ValidateSource(); err != nil {
			return locale.Errorf("services.%s: %w", "services.%s：%w", alias, err)
		}
		if s.Route != nil {
			if !strings.HasPrefix(s.Route.Prefix, "/") || strings.ContainsAny(s.Route.Prefix, " \t\r\n") {
				return locale.Errorf("services.%s.route %q must start with /", "services.%s.route %q 必须以 / 开头", alias, s.Route.Prefix)
			}
			if prev, ok := seenRoutes[s.Route.Prefix]; ok {
				return locale.Errorf("route %s conflicts between %s and %s", "路由 %s 在服务 %s 与 %s 之间冲突", s.Route.Prefix, prev, alias)
			}
			seenRoutes[s.Route.Prefix] = alias
		}
		if s.Ports != nil {
			if err := reservePort(s.Ports.HTTP, "services."+alias+".ports.http"); err != nil {
				return err
			}
			if err := reservePort(s.Ports.GRPC, "services."+alias+".ports.grpc"); err != nil {
				return err
			}
			if err := reservePort(s.Ports.WS, "services."+alias+".ports.ws"); err != nil {
				return err
			}
			if err := reservePort(s.Ports.Health, "services."+alias+".ports.health"); err != nil {
				return err
			}
		}
		switch s.EffectiveConfigMode() {
		case "local":
		case "etcd":
			if !m.EtcdEnabled() {
				return locale.Errorf("services.%s.configMode=etcd requires infra.etcd.enabled: true", "services.%s.configMode 为 etcd 时必须开启 infra.etcd.enabled: true", alias)
			}
		default:
			return locale.Errorf("services.%s.configMode must be local or etcd", "services.%s.configMode 必须为 local 或 etcd", alias)
		}
		if s.EnvFile != "" && !filepath.IsLocal(s.EnvFile) {
			return locale.Errorf("services.%s.envFile must be inside the workspace directory", "services.%s.envFile 必须位于工作区目录内", alias)
		}
		if s.OverrideFile != "" && !filepath.IsLocal(s.OverrideFile) {
			return locale.Errorf("services.%s.overrideFile must be inside the workspace directory", "services.%s.overrideFile 必须位于工作区目录内", alias)
		}
		for _, key := range keys(s.GRPCClients) {
			t := s.GRPCClients[key]
			count := 0
			if t.Target != "" {
				count++
			}
			if t.Address != "" {
				count++
			}
			if t.ServiceName != "" {
				count++
			}
			if count != 1 {
				return locale.Errorf("services.%s.grpcClients.%s must specify exactly one of target, address, or serviceName", "services.%s.grpcClients.%s 必须在 target、address、serviceName 中且仅指定一项", alias, key)
			}
			if t.Target != "" {
				if _, ok := m.Services[t.Target]; !ok {
					return locale.Errorf("services.%s.grpcClients.%s references unknown service %q", "services.%s.grpcClients.%s 引用了未知服务 %q", alias, key, t.Target)
				}
			}
			if t.Address != "" {
				if _, _, err := net.SplitHostPort(t.Address); err != nil {
					return locale.Errorf("services.%s.grpcClients.%s address %q must be host:port", "services.%s.grpcClients.%s 地址 %q 必须是 主机:端口 格式", alias, key, t.Address)
				}
			}
			if t.ServiceName != "" && !m.EtcdEnabled() {
				return locale.Errorf("services.%s.grpcClients.%s discovery requires infra.etcd.enabled: true", "services.%s.grpcClients.%s 使用服务发现时必须开启 infra.etcd.enabled: true", alias, key)
			}
		}
	}
	return nil
}

// NormalizeGoModulePrefix trims a trailing slash and validates prefix as a Go module path prefix.
func NormalizeGoModulePrefix(raw string) (string, error) {
	prefix := strings.TrimSpace(raw)
	if prefix == "" {
		return "", nil
	}
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" || strings.HasSuffix(prefix, "/") {
		return "", locale.Errorf("invalid goModulePrefix %q", "goModulePrefix %q 无效", raw)
	}
	if err := module.CheckPath(prefix + "/service"); err != nil {
		return "", locale.Errorf("invalid goModulePrefix %q: %w", "goModulePrefix %q 无效：%w", raw, err)
	}
	return prefix, nil
}

// NormalizeGoProxy trims surrounding whitespace and validates a Go GOPROXY value
// (comma- or pipe-separated list of http(s)/file URLs, "direct", or "off").
func NormalizeGoProxy(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if strings.ContainsAny(v, " \t\r\n") {
		return "", locale.Errorf("invalid goProxy %q (must not contain whitespace)", "goProxy %q 无效（不能包含空白字符）", raw)
	}
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' })
	if len(parts) == 0 || strings.HasPrefix(v, ",") || strings.HasPrefix(v, "|") || strings.HasSuffix(v, ",") || strings.HasSuffix(v, "|") ||
		strings.Contains(v, ",,") || strings.Contains(v, "||") || strings.Contains(v, ",|") || strings.Contains(v, "|,") {
		return "", locale.Errorf("invalid goProxy %q (example: https://goproxy.cn,direct)", "goProxy %q 无效（示例：https://goproxy.cn,direct）", raw)
	}
	for _, part := range parts {
		if part == "direct" || part == "off" {
			continue
		}
		u, err := url.Parse(part)
		if err != nil {
			return "", locale.Errorf("invalid goProxy entry %q (example: https://goproxy.cn,direct)", "goProxy 项 %q 无效（示例：https://goproxy.cn,direct）", part)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			if u.Host == "" {
				return "", locale.Errorf("invalid goProxy entry %q (missing host)", "goProxy 项 %q 无效（缺少主机地址）", part)
			}
		case "file":
			if u.Path == "" {
				return "", locale.Errorf("invalid goProxy entry %q (missing file path)", "goProxy 项 %q 无效（缺少文件路径）", part)
			}
		default:
			return "", locale.Errorf("invalid goProxy entry %q (use http, https, file, direct, or off)", "goProxy 项 %q 无效（请使用 http、https、file、direct 或 off）", part)
		}
	}
	return v, nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// marshalYAML2 encodes v as YAML using 2-space indentation (never tabs or 4 spaces).
func marshalYAML2(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
