// Package stack describes a deployment independently of its service repositories.
package stack

import (
	"errors"
	"fmt"
	"io"
	"maps"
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

const ManifestFile = "goairix.stack.yaml"

// Manifest contains the portable inputs for one local deployment.
type Manifest struct {
	SchemaVersion int    `yaml:"schemaVersion"`
	Name          string `yaml:"name"`
	// GoModulePrefix supplies the default module path for newly created services.
	GoModulePrefix string             `yaml:"goModulePrefix,omitempty"`
	Backends       map[string]Backend `yaml:"backends,omitempty"`
	ConfigCenter   *ConfigCenter      `yaml:"configCenter,omitempty"`
	Registry       *Registry          `yaml:"registry,omitempty"`
	Gateway        *Gateway           `yaml:"gateway,omitempty"`
	Network        *Network           `yaml:"network,omitempty"`
	Services       map[string]Service `yaml:"services,omitempty"`
}

type Backend struct {
	Driver    string   `yaml:"driver"`
	Mode      string   `yaml:"mode"`
	ClusterID string   `yaml:"clusterID,omitempty"`
	Members   int      `yaml:"members,omitempty"`
	Endpoints []string `yaml:"endpoints,omitempty"`
	Auth      Auth     `yaml:"auth,omitempty"`
	TLS       TLS      `yaml:"tls,omitempty"`
}

// Auth stores environment variable names. Values are resolved for the consumer process.
type Auth struct {
	UsernameEnv string `yaml:"usernameEnv,omitempty"`
	PasswordEnv string `yaml:"passwordEnv,omitempty"`
}

type TLS struct {
	CAFile string `yaml:"caFile,omitempty"`
}

type ConfigCenter struct {
	Backend     string `yaml:"backend"`
	KeyPrefix   string `yaml:"keyPrefix"`
	Auth        Auth   `yaml:"auth,omitempty"`
	PublishAuth Auth   `yaml:"publishAuth,omitempty"`
}

type Registry struct {
	HTTP *RegistryBinding `yaml:"http,omitempty"`
	GRPC *RegistryBinding `yaml:"grpc,omitempty"`
}

type RegistryBinding struct {
	ReadAuth Auth   `yaml:"readAuth,omitempty"`
	Backend  string `yaml:"backend"`
	Prefix   string `yaml:"prefix"`
	Auth     Auth   `yaml:"auth,omitempty"`
}

type Network struct {
	External string `yaml:"external"`
}

type Gateway struct {
	Path       string            `yaml:"path,omitempty"`
	Repo       string            `yaml:"repo,omitempty"`
	Branch     string            `yaml:"branch,omitempty"`
	Mode       string            `yaml:"mode"`
	Listen     string            `yaml:"listen,omitempty"`
	BaseURL    string            `yaml:"baseURL,omitempty"`
	ConfigFrom ConfigFrom        `yaml:"configFrom" json:"RoutesFrom"`
	Discovery  string            `yaml:"discovery"`
	Pools      map[string]string `yaml:"pools,omitempty"`
}

// UnmarshalYAML accepts the original manifest spelling while preserving strict field checks.
func (g *Gateway) UnmarshalYAML(decode func(any) error) error {
	type plain Gateway
	var input struct {
		Values plain      `yaml:",inline"`
		Legacy ConfigFrom `yaml:"routesFrom"`
	}
	if err := decode(&input); err != nil {
		return err
	}
	var fields map[string]yaml.Node
	if err := decode(&fields); err != nil {
		return err
	}
	if _, legacy := fields["routesFrom"]; legacy {
		if _, current := fields["configFrom"]; current {
			return locale.Errorf("gateway: specify only configFrom; remove routesFrom", "gateway 中只能指定一个配置来源，请保留 configFrom 并移除 routesFrom")
		}
		input.Values.ConfigFrom = input.Legacy
	}
	*g = Gateway(input.Values)
	return nil
}

// ConfigFrom locates the complete gateway configuration document.
type ConfigFrom struct {
	PublishAuth Auth   `yaml:"publishAuth,omitempty"`
	File        string `yaml:"file,omitempty"`
	Type        string `yaml:"type"`
	Backend     string `yaml:"backend,omitempty"`
	Key         string `yaml:"key,omitempty"`
	Auth        Auth   `yaml:"auth,omitempty"`
}

// Service binds a checked-out project to the selected deployment resources.
type Service struct {
	Path        string                `yaml:"path"`
	Repo        string                `yaml:"repo,omitempty"`
	Branch      string                `yaml:"branch,omitempty"`
	ConfigFile  string                `yaml:"configFile,omitempty"`
	EnvFile     string                `yaml:"envFile,omitempty"`
	ConfigKey   string                `yaml:"configKey,omitempty"`
	SeedFile    string                `yaml:"seedFile,omitempty"`
	HTTP        *HTTPBinding          `yaml:"http,omitempty"`
	GRPC        *GRPCBinding          `yaml:"grpc,omitempty"`
	GRPCClients map[string]GRPCTarget `yaml:"grpcClients,omitempty"`
	Build       *Build                `yaml:"build,omitempty"`
}

type Build struct {
	Dockerfile string `yaml:"dockerfile"`
}
type HTTPBinding struct {
	Probe   *RouteProbe `yaml:"probe,omitempty"`
	Route   *Route      `yaml:"route,omitempty"`
	Publish string      `yaml:"publish,omitempty"`
}
type Route struct {
	Prefix      string `yaml:"prefix"`
	StripPrefix bool   `yaml:"stripPrefix,omitempty"`
}
type GRPCBinding struct {
	Register bool `yaml:"register"`
}
type GRPCTarget struct {
	Mode        string `yaml:"mode"`
	ServiceName string `yaml:"serviceName,omitempty"`
	Address     string `yaml:"address,omitempty"`
}

var validStackName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
var validEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

func keys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// Load reads exactly one schema-checked manifest. Unknown keys are errors.
func Load(root string) (Manifest, error) {
	var m Manifest
	f, err := os.Open(filepath.Join(root, ManifestFile))
	if err != nil {
		return m, err
	}
	defer func() { _ = f.Close() }()
	d := yaml.NewDecoder(f)
	d.KnownFields(true)
	if err = d.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	var trailing yaml.Node
	if err = d.Decode(&trailing); !errors.Is(err, io.EOF) {
		return m, locale.Errorf("%s must contain one YAML document", "%s 必须包含一个 YAML 文档", ManifestFile)
	}
	return m, m.Validate()
}

func validName(name string) bool { return len(name) <= 63 && validStackName.MatchString(name) }

func checkAuth(a Auth) error {
	if a == (Auth{}) {
		return nil
	}
	if !validEnvName.MatchString(a.UsernameEnv) || !validEnvName.MatchString(a.PasswordEnv) {
		return locale.Errorf("usernameEnv and passwordEnv must name environment variables", "usernameEnv 和 passwordEnv 必须填写环境变量名")
	}
	return nil
}

func checkWebURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func checkBackend(b Backend) error {
	if b.Driver != "etcd" {
		return locale.Errorf("unsupported backend driver %q", "不支持的后端驱动 %q", b.Driver)
	}
	switch b.Mode {
	case "managed":
		if b.Members != 1 && b.Members != 3 {
			return locale.Errorf("managed etcd members must be 1 or 3", "托管 etcd 的节点数必须为 1 或 3")
		}
		if b.ClusterID != "" || len(b.Endpoints) > 0 || b.Auth != (Auth{}) || b.TLS != (TLS{}) {
			return locale.Errorf("external connection settings on managed etcd", "托管 etcd 无需填写外部连接配置")
		}
	case "external":
		id, err := strconv.ParseUint(b.ClusterID, 16, 64)
		if err != nil || id == 0 || len(b.Endpoints) == 0 || b.Members != 0 {
			return locale.Errorf("external etcd needs endpoints and a hexadecimal clusterID, without members", "外部 etcd 需要端点和十六进制 clusterID，请移除 members 配置")
		}
		for _, ep := range b.Endpoints {
			if !checkWebURL(ep) {
				return locale.Errorf("expected an HTTP(S) etcd endpoint without credentials or query", "etcd 端点须为 HTTP(S) 地址，地址中不能包含凭据或查询参数")
			}
		}
		return checkAuth(b.Auth)
	default:
		return locale.Errorf("backend mode must be external or managed", "后端模式应为 external 或 managed")
	}
	return nil
}

func checkSocket(address string) bool {
	_, p, err := net.SplitHostPort(address)
	n, e := strconv.Atoi(p)
	return err == nil && e == nil && n > 0 && n <= 65535
}

func (m Manifest) checkBinding(backend, location string, a Auth) error {
	if _, ok := m.Backends[backend]; !ok {
		return locale.Errorf("unknown backend %q", "未知后端 %q", backend)
	}
	if location == "" {
		return locale.Errorf("empty etcd key or prefix", "etcd 键或前缀不能为空")
	}
	return checkAuth(a)
}

func (m Manifest) serviceModule(name string) string {
	return strings.TrimSuffix(m.GoModulePrefix, "/") + "/" + name
}

// Validate checks cross-references before planning or creating resources.
func (m Manifest) Validate() error {
	if m.SchemaVersion != 1 || !validName(m.Name) {
		return locale.Errorf("stack requires schemaVersion 1 and a lowercase project name", "stack 的 schemaVersion 应为 1，项目名须使用小写格式")
	}
	if m.GoModulePrefix != "" {
		// Check a child path: the prefix itself need not be a valid standalone module (e.g. example.org/v1).
		if err := module.CheckPath(m.serviceModule("service")); err != nil {
			return locale.Errorf("invalid goModulePrefix %q: %w", "goModulePrefix %q 无效：%w", m.GoModulePrefix, err)
		}
	}
	for _, key := range keys(m.Backends) {
		if !validName(key) {
			return locale.Errorf("invalid backend name %q", "后端名称 %q 无效", key)
		}
		if err := checkBackend(m.Backends[key]); err != nil {
			return locale.Errorf("backends.%s: %w", "backends.%s：%w", key, err)
		}
	}
	if c := m.ConfigCenter; c != nil {
		if err := m.checkBinding(c.Backend, c.KeyPrefix, c.Auth); err != nil {
			return locale.Errorf("configCenter: %w", "configCenter：%w", err)
		}
		if err := checkAuth(c.PublishAuth); err != nil {
			return err
		}
	}
	if r := m.Registry; r != nil {
		for _, b := range []*RegistryBinding{r.HTTP, r.GRPC} {
			if b != nil {
				if err := checkAuth(b.ReadAuth); err != nil {
					return err
				}
				if err := m.checkBinding(b.Backend, b.Prefix, b.Auth); err != nil {
					return locale.Errorf("registry: %w", "registry：%w", err)
				}
			}
		}
	}
	if g := m.Gateway; g != nil {
		switch g.Mode {
		case "external":
			if g.Path != "" || g.Repo != "" || g.Branch != "" {
				return locale.Errorf("external gateway cannot bind source code", "外部网关不能绑定源码")
			}
			if !checkWebURL(g.BaseURL) || g.Listen != "" {
				return locale.Errorf("external gateway needs baseURL and cannot own a listener", "外部网关需要 baseURL，请移除监听地址配置")
			}
		case "managed":
			if err := (Service{Repo: g.Repo, Branch: g.Branch}).ValidateSource(); err != nil {
				return fmt.Errorf("gateway: %w", err)
			}
			if !checkSocket(g.Listen) || g.BaseURL != "" {
				return locale.Errorf("managed gateway needs a listen address", "托管网关需要有效的监听地址")
			}
		default:
			return locale.Errorf("invalid gateway mode", "网关模式无效，请选择 none、managed 或 external")
		}
		switch g.Discovery {
		case "registry":
			if m.Registry == nil || m.Registry.HTTP == nil {
				return locale.Errorf("gateway discovery requires registry.http", "网关服务发现需要配置 registry.http")
			}
		case "static":
		default:
			return locale.Errorf("gateway discovery must be registry or static", "网关服务发现方式应为 registry 或 static")
		}
		r := g.ConfigFrom
		if r.PublishAuth != (Auth{}) {
			if g.Mode != "managed" || r.Type != "etcd" {
				return fmt.Errorf("gateway publishAuth requires a managed gateway with etcd configuration")
			}
			if err := checkAuth(r.PublishAuth); err != nil {
				return err
			}
		}
		if r.File != "" && (r.Type != "file" || g.Mode != "external" || !filepath.IsLocal(r.File)) {
			return locale.Errorf("configFrom.file must name a complete external gateway configuration relative to the stack directory", "configFrom.file 必须是完整外部网关配置文件相对于 stack 目录的路径")
		}
		switch r.Type {
		case "file":
			if r.Backend != "" || r.Key != "" || r.Auth != (Auth{}) {
				return locale.Errorf("file gateway configuration cannot bind etcd", "文件网关配置不支持绑定 etcd")
			}
		case "etcd":
			if err := m.checkBinding(r.Backend, r.Key, r.Auth); err != nil {
				return locale.Errorf("configFrom: %w", "configFrom：%w", err)
			}
		default:
			return locale.Errorf("configFrom.type must be file or etcd", "configFrom.type 应为 file 或 etcd")
		}
		for _, pool := range g.Pools {
			if pool != "dedicated" && pool != "join" {
				return locale.Errorf("gateway pool must be dedicated or join", "网关服务池策略应为 dedicated 或 join")
			}
		}
	}
	for _, a := range keys(m.Services) {
		s := m.Services[a]
		if !validName(a) || s.Path == "" {
			return locale.Errorf("invalid service name or path %q", "服务名称或路径 %q 无效", a)
		}
		if err := s.ValidateSource(); err != nil {
			return locale.Errorf("services.%s: %w", "服务 %s：%w", a, err)
		}
		if s.ConfigKey != "" && m.ConfigCenter == nil || s.SeedFile != "" && s.ConfigKey == "" {
			return locale.Errorf("%s: configKey requires configCenter; seedFile requires configKey", "%s：configKey 需要 configCenter，seedFile 需要 configKey", a)
		}
		if s.GRPC != nil && s.GRPC.Register && (m.Registry == nil || m.Registry.GRPC == nil) {
			return locale.Errorf("%s: missing registry.grpc", "%s：缺少 registry.grpc", a)
		}
		if h := s.HTTP; h != nil {
			if h.Probe != nil && !validRouteProbe(h.Route, h.Probe) {
				return locale.Errorf("%s: invalid read-only route probe", "%s：只读路由探测配置无效", a)
			}
			if h.Route != nil && (m.Gateway == nil || !strings.HasPrefix(h.Route.Prefix, "/")) {
				return locale.Errorf("%s: route requires gateway and absolute prefix", "%s：路由需要网关和以 / 开头的前缀", a)
			}
			if h.Publish != "" && !checkSocket(h.Publish) {
				return locale.Errorf("%s: invalid http.publish", "%s：http.publish 地址无效", a)
			}
		}
	}
	return nil
}
