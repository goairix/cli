// Package stack manages a local multi-service development workspace independently of its service repositories.
package stack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/version"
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
	ManifestFile              = "goairix.stack.yaml"
	CurrentSchemaVersion      = 2
	DefaultGatewayListen      = "127.0.0.1:8080"
	DefaultGatewayRoutePrefix = "/v1"
)

// Manifest describes a local multi-service development workspace.
type Manifest struct {
	SchemaVersion  int                `yaml:"schemaVersion"`
	Name           string             `yaml:"name"`
	GoVersion      string             `yaml:"goVersion,omitempty"`
	GoModulePrefix string             `yaml:"goModulePrefix,omitempty"`
	GoProxy        string             `yaml:"goProxy,omitempty"`
	Modules        []string           `yaml:"modules,omitempty"` // optional extra local Go module directories (e.g. ./proto, ./pkg) included in workspace go.work
	Image          *ImageConfig       `yaml:"image,omitempty"`
	Infra          *Infra             `yaml:"infra,omitempty"`
	Gateway        *Gateway           `yaml:"gateway,omitempty"`
	Services       map[string]Service `yaml:"services,omitempty"`
}

// ImageConfig configures default Docker/OCI image naming, tags, platforms, base images, and build arguments for `goairix stack build`.
type ImageConfig struct {
	Registry     string            `yaml:"registry,omitempty"`     // optional registry/namespace prefix, e.g. registry.example.com/team
	Format       string            `yaml:"format,omitempty"`       // image name template with {registry}, {workspace}, {service}, {app}, {tag}
	Tag          string            `yaml:"tag,omitempty"`          // default tag: latest, git-sha, git-tag, or literal
	Platforms    []string          `yaml:"platforms,omitempty"`    // default target platforms (empty = host arch)
	Push         bool              `yaml:"push,omitempty"`         // push built images by default
	Dockerfile   string            `yaml:"dockerfile,omitempty"`   // default Dockerfile path relative to service directory
	BuilderImage string            `yaml:"builderImage,omitempty"` // custom builder base image (e.g. registry.corp.com/library/golang:1.26.11-alpine)
	RuntimeImage string            `yaml:"runtimeImage,omitempty"` // custom runtime base image (e.g. registry.corp.com/library/alpine:3.21)
	AlpineMirror string            `yaml:"alpineMirror,omitempty"` // optional Alpine apk mirror host (e.g. mirrors.aliyun.com)
	BuildArgs    map[string]string `yaml:"buildArgs,omitempty"`    // default --build-arg key/value pairs
	Secrets      []string          `yaml:"secrets,omitempty"`      // default BuildKit --secret specs (e.g. id=netrc,src=~/.netrc)
	SSH          []string          `yaml:"ssh,omitempty"`          // default BuildKit --ssh specs (e.g. default or github=~/.ssh/id_ed25519)
}

// ServiceImageOverride allows per-service or gateway image customization in goairix.stack.yaml.
type ServiceImageOverride struct {
	Name         string            `yaml:"name,omitempty"`         // explicit repository override (without tag), e.g. registry.example.com/custom-api
	Tag          string            `yaml:"tag,omitempty"`          // per-service tag override
	Dockerfile   string            `yaml:"dockerfile,omitempty"`   // per-service Dockerfile path relative to service directory
	Platforms    []string          `yaml:"platforms,omitempty"`    // per-service platforms override
	BuilderImage string            `yaml:"builderImage,omitempty"` // per-service builder base image override
	RuntimeImage string            `yaml:"runtimeImage,omitempty"` // per-service runtime base image override
	AlpineMirror string            `yaml:"alpineMirror,omitempty"` // per-service Alpine apk mirror override
	BuildArgs    map[string]string `yaml:"buildArgs,omitempty"`    // merged on top of workspace image.buildArgs
	Secrets      []string          `yaml:"secrets,omitempty"`      // merged on top of workspace image.secrets (by id)
	SSH          []string          `yaml:"ssh,omitempty"`          // merged on top of workspace image.ssh (by id)
}

// Infra declares optional local development infrastructure (single-node containers or external shared instances).
type Infra struct {
	Etcd     *EtcdInfra     `yaml:"etcd,omitempty"`
	Postgres *PostgresInfra `yaml:"postgres,omitempty"`
	MySQL    *MySQLInfra    `yaml:"mysql,omitempty"`
	Redis    *RedisInfra    `yaml:"redis,omitempty"`
	RabbitMQ *RabbitMQInfra `yaml:"rabbitmq,omitempty"`
	MinIO    *MinIOInfra    `yaml:"minio,omitempty"`
}

// PostgresInfra configures a local single-node PostgreSQL container or an external PostgreSQL instance.
type PostgresInfra struct {
	Enabled  bool   `yaml:"enabled"`
	External bool   `yaml:"external,omitempty"`
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	Image    string `yaml:"image,omitempty"`
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	Database string `yaml:"database,omitempty"` // optional workspace-wide shared default database (empty = isolated DB per service)
}

// MySQLInfra configures a local single-node MySQL container or an external MySQL instance.
type MySQLInfra struct {
	Enabled  bool   `yaml:"enabled"`
	External bool   `yaml:"external,omitempty"`
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	Image    string `yaml:"image,omitempty"`
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	Database string `yaml:"database,omitempty"` // optional workspace-wide shared default database (empty = isolated DB per service)
}

// RedisInfra configures a local single-node Redis container or an external Redis instance.
type RedisInfra struct {
	Enabled  bool   `yaml:"enabled"`
	External bool   `yaml:"external,omitempty"`
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	Image    string `yaml:"image,omitempty"`
	Password string `yaml:"password,omitempty"`
}

// RabbitMQInfra configures a local single-node RabbitMQ container (with management UI) or an external instance.
type RabbitMQInfra struct {
	Enabled  bool   `yaml:"enabled"`
	External bool   `yaml:"external,omitempty"`
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	UIPort   int    `yaml:"uiPort,omitempty"`
	Image    string `yaml:"image,omitempty"`
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	VHost    string `yaml:"vhost,omitempty"`
}

// MinIOInfra configures a local single-node MinIO S3 container or an external MinIO/S3 endpoint.
type MinIOInfra struct {
	Enabled   bool   `yaml:"enabled"`
	External  bool   `yaml:"external,omitempty"`
	Host      string `yaml:"host,omitempty"`
	Port      int    `yaml:"port,omitempty"`
	UIPort    int    `yaml:"uiPort,omitempty"`
	Image     string `yaml:"image,omitempty"`
	AccessKey string `yaml:"accessKey,omitempty"`
	SecretKey string `yaml:"secretKey,omitempty"`
	Bucket    string `yaml:"bucket,omitempty"`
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
	Enabled        bool                  `yaml:"enabled"`
	Path           string                `yaml:"path,omitempty"`
	Repo           string                `yaml:"repo,omitempty"`
	Branch         string                `yaml:"branch,omitempty"`
	Listen         string                `yaml:"listen,omitempty"`
	RoutePrefix    string                `yaml:"routePrefix,omitempty"`    // optional global entry prefix (e.g. /v1), stripped before route matching
	PreserveRoutes bool                  `yaml:"preserveRoutes,omitempty"` // preserve routes defined in gateway.yaml and still register/expose HTTP services
	Discovery      string                `yaml:"discovery,omitempty"`
	ConfigMode     string                `yaml:"configMode,omitempty"` // "" (auto: etcd if infra.etcd enabled, else local) | local | etcd
	Image          *ServiceImageOverride `yaml:"image,omitempty"`
}

// Service binds one local Goairix service repository into the workspace.
type Service struct {
	Path         string                `yaml:"path"`
	Repo         string                `yaml:"repo,omitempty"`
	Branch       string                `yaml:"branch,omitempty"`
	Route        *Route                `yaml:"route,omitempty"`
	Ports        *ServicePorts         `yaml:"ports,omitempty"`
	ConfigMode   string                `yaml:"configMode,omitempty"`
	Database     string                `yaml:"database,omitempty"`
	EnvFile      string                `yaml:"envFile,omitempty"`
	OverrideFile string                `yaml:"overrideFile,omitempty"`
	GoWork       *bool                 `yaml:"goWork,omitempty"`
	Image        *ServiceImageOverride `yaml:"image,omitempty"`
	GRPCClients  map[string]GRPCTarget `yaml:"grpcClients,omitempty"`
}

// GoWorkEnabled reports whether this service participates in the workspace go.work file (default true).
func (s Service) GoWorkEnabled() bool {
	return s.GoWork == nil || *s.GoWork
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
var dbNamePattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)

func validName(s string) bool { return len(s) <= 63 && stackName.MatchString(s) }

func validDatabaseName(s string) bool { return len(s) <= 63 && dbNamePattern.MatchString(s) }

// ValidateDatabaseName checks whether a database name is safe for SQL DDL and stack manifests.
func ValidateDatabaseName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || !validDatabaseName(trimmed) {
		return locale.Errorf("invalid database name %q (use letters, digits, underscores, or hyphens, starting with a letter or underscore)", "数据库名 %q 无效（仅支持字母、数字、下划线或短横线，且须以字母或下划线开头）", name)
	}
	return nil
}

// NormalizeGoVersion validates and normalizes an optional Go version string (e.g. "1.26.11" or "go1.26.11")
// to its canonical manifest form without the "go" prefix (e.g. "1.26.11"). Empty input returns "".
func NormalizeGoVersion(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	v = strings.TrimPrefix(v, "go")
	goVer := "go" + v
	if !version.IsValid(goVer) {
		return "", locale.Errorf("invalid goVersion %q (expected e.g. %s)", "goVersion %q 无效（例如 %s）", raw, strings.TrimPrefix(minimumGo, "go"))
	}
	if version.Compare(goVer, minimumGo) < 0 {
		return "", locale.Errorf("goVersion %q is below minimum required %s", "goVersion %q 低于最低要求版本 %s", raw, strings.TrimPrefix(minimumGo, "go"))
	}
	return v, nil
}

// EffectiveGoVersion returns the workspace's target Go toolchain version with "go" prefix (default minimumGo).
func (m Manifest) EffectiveGoVersion() string {
	if norm, err := NormalizeGoVersion(m.GoVersion); err == nil && norm != "" {
		return "go" + norm
	}
	return minimumGo
}

// SharedDatabaseName returns the optional workspace-wide shared default database configured
// on infra.postgres.database or infra.mysql.database for the requested SQL driver.
func (m Manifest) SharedDatabaseName(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres":
		if m.PostgresEnabled() {
			return strings.TrimSpace(m.Infra.Postgres.Database)
		}
	case "mysql":
		if m.MySQLEnabled() {
			return strings.TrimSpace(m.Infra.MySQL.Database)
		}
	case "":
		if m.PostgresEnabled() && strings.TrimSpace(m.Infra.Postgres.Database) != "" {
			return strings.TrimSpace(m.Infra.Postgres.Database)
		}
		if m.MySQLEnabled() {
			return strings.TrimSpace(m.Infra.MySQL.Database)
		}
	}
	return ""
}

// EtcdEnabled reports whether local single-node etcd is enabled.
func (m Manifest) EtcdEnabled() bool {
	return m.Infra != nil && m.Infra.Etcd != nil && m.Infra.Etcd.Enabled
}

// EtcdUIEnabled reports whether the optional local etcd-manager UI is enabled.
func (m Manifest) EtcdUIEnabled() bool {
	return m.EtcdEnabled() && m.Infra.Etcd.UI
}

// PostgresEnabled reports whether PostgreSQL is enabled (local container or external).
func (m Manifest) PostgresEnabled() bool {
	return m.Infra != nil && m.Infra.Postgres != nil && m.Infra.Postgres.Enabled
}

// PostgresLocal reports whether a local Docker PostgreSQL container should be started.
func (m Manifest) PostgresLocal() bool { return m.PostgresEnabled() && !m.Infra.Postgres.External }

// MySQLEnabled reports whether MySQL is enabled (local container or external).
func (m Manifest) MySQLEnabled() bool {
	return m.Infra != nil && m.Infra.MySQL != nil && m.Infra.MySQL.Enabled
}

// MySQLLocal reports whether a local Docker MySQL container should be started.
func (m Manifest) MySQLLocal() bool { return m.MySQLEnabled() && !m.Infra.MySQL.External }

// RedisEnabled reports whether Redis is enabled (local container or external).
func (m Manifest) RedisEnabled() bool {
	return m.Infra != nil && m.Infra.Redis != nil && m.Infra.Redis.Enabled
}

// RedisLocal reports whether a local Docker Redis container should be started.
func (m Manifest) RedisLocal() bool { return m.RedisEnabled() && !m.Infra.Redis.External }

// RabbitMQEnabled reports whether RabbitMQ is enabled (local container or external).
func (m Manifest) RabbitMQEnabled() bool {
	return m.Infra != nil && m.Infra.RabbitMQ != nil && m.Infra.RabbitMQ.Enabled
}

// RabbitMQLocal reports whether a local Docker RabbitMQ container should be started.
func (m Manifest) RabbitMQLocal() bool { return m.RabbitMQEnabled() && !m.Infra.RabbitMQ.External }

// MinIOEnabled reports whether MinIO is enabled (local container or external).
func (m Manifest) MinIOEnabled() bool {
	return m.Infra != nil && m.Infra.MinIO != nil && m.Infra.MinIO.Enabled
}

// MinIOLocal reports whether a local Docker MinIO container should be started.
func (m Manifest) MinIOLocal() bool { return m.MinIOEnabled() && !m.Infra.MinIO.External }

// HasLocalDockerInfra reports whether any workspace middleware needs local Docker containers.
func (m Manifest) HasLocalDockerInfra() bool {
	return m.EtcdEnabled() || m.PostgresLocal() || m.MySQLLocal() || m.RedisLocal() || m.RabbitMQLocal() || m.MinIOLocal()
}

// HasAnyInfra reports whether any workspace middleware (local or external) is enabled.
func (m Manifest) HasAnyInfra() bool {
	return m.EtcdEnabled() || m.PostgresEnabled() || m.MySQLEnabled() || m.RedisEnabled() || m.RabbitMQEnabled() || m.MinIOEnabled()
}

func (p *PostgresInfra) EffectiveHost() string {
	if p != nil && p.External && strings.TrimSpace(p.Host) != "" {
		return strings.TrimSpace(p.Host)
	}
	return "127.0.0.1"
}

func (p *PostgresInfra) EffectiveImage() string {
	if p != nil && strings.TrimSpace(p.Image) != "" {
		return strings.TrimSpace(p.Image)
	}
	return defaultPostgresImage
}

func (p *PostgresInfra) EffectiveUsername() string {
	if p != nil && strings.TrimSpace(p.Username) != "" {
		return strings.TrimSpace(p.Username)
	}
	return "postgres"
}

func (p *PostgresInfra) EffectivePassword() string {
	if p != nil && p.Password != "" {
		return p.Password
	}
	return "postgres"
}

func (my *MySQLInfra) EffectiveHost() string {
	if my != nil && my.External && strings.TrimSpace(my.Host) != "" {
		return strings.TrimSpace(my.Host)
	}
	return "127.0.0.1"
}

func (my *MySQLInfra) EffectiveImage() string {
	if my != nil && strings.TrimSpace(my.Image) != "" {
		return strings.TrimSpace(my.Image)
	}
	return defaultMySQLImage
}

func (my *MySQLInfra) EffectiveUsername() string {
	if my != nil && strings.TrimSpace(my.Username) != "" {
		return strings.TrimSpace(my.Username)
	}
	return "root"
}

func (my *MySQLInfra) EffectivePassword() string {
	if my != nil && my.Password != "" {
		return my.Password
	}
	return "mysql"
}

func (r *RedisInfra) EffectiveHost() string {
	if r != nil && r.External && strings.TrimSpace(r.Host) != "" {
		return strings.TrimSpace(r.Host)
	}
	return "127.0.0.1"
}

func (r *RedisInfra) EffectiveImage() string {
	if r != nil && strings.TrimSpace(r.Image) != "" {
		return strings.TrimSpace(r.Image)
	}
	return defaultRedisImage
}

func (mq *RabbitMQInfra) EffectiveHost() string {
	if mq != nil && mq.External && strings.TrimSpace(mq.Host) != "" {
		return strings.TrimSpace(mq.Host)
	}
	return "127.0.0.1"
}

func (mq *RabbitMQInfra) EffectiveImage() string {
	if mq != nil && strings.TrimSpace(mq.Image) != "" {
		return strings.TrimSpace(mq.Image)
	}
	return defaultRabbitMQImage
}

func (mq *RabbitMQInfra) EffectiveUsername() string {
	if mq != nil && strings.TrimSpace(mq.Username) != "" {
		return strings.TrimSpace(mq.Username)
	}
	return "guest"
}

func (mq *RabbitMQInfra) EffectivePassword() string {
	if mq != nil && mq.Password != "" {
		return mq.Password
	}
	return "guest"
}

func (mq *RabbitMQInfra) EffectiveVHost() string {
	if mq != nil && strings.TrimSpace(mq.VHost) != "" {
		return strings.TrimSpace(mq.VHost)
	}
	return "/"
}

func (mi *MinIOInfra) EffectiveHost() string {
	if mi != nil && mi.External && strings.TrimSpace(mi.Host) != "" {
		return strings.TrimSpace(mi.Host)
	}
	return "127.0.0.1"
}

func (mi *MinIOInfra) EffectiveImage() string {
	if mi != nil && strings.TrimSpace(mi.Image) != "" {
		return strings.TrimSpace(mi.Image)
	}
	return defaultMinIOImage
}

func (mi *MinIOInfra) EffectiveAccessKey() string {
	if mi != nil && strings.TrimSpace(mi.AccessKey) != "" {
		return strings.TrimSpace(mi.AccessKey)
	}
	return "minioadmin"
}

func (mi *MinIOInfra) EffectiveSecretKey() string {
	if mi != nil && mi.SecretKey != "" {
		return mi.SecretKey
	}
	return "minioadmin"
}

func (mi *MinIOInfra) EffectiveBucket(fallback string) string {
	if mi != nil && strings.TrimSpace(mi.Bucket) != "" {
		return strings.TrimSpace(mi.Bucket)
	}
	return fallback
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
	return m.EffectiveKeyPrefix() + "/config/" + alias + ".yaml"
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

// NormalizeGatewayRoutePrefix validates and normalizes gateway.routePrefix (e.g. "/v1/" -> "/v1").
// Empty input (or bare "/") normalizes to "" (no global prefix).
func NormalizeGatewayRoutePrefix(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \t\r\n") {
		return "", locale.Errorf(
			"gateway.routePrefix %q must start with '/' and contain no whitespace",
			"gateway.routePrefix %q 必须以 '/' 开头且不能包含空白字符",
			raw,
		)
	}
	return strings.TrimRight(v, "/"), nil
}

// EffectiveRoutePrefix returns the normalized global gateway route prefix (e.g. "/v1"), or "" when unset.
func (g *Gateway) EffectiveRoutePrefix() string {
	if g == nil {
		return ""
	}
	norm, err := NormalizeGatewayRoutePrefix(g.RoutePrefix)
	if err != nil {
		return strings.TrimRight(strings.TrimSpace(g.RoutePrefix), "/")
	}
	return norm
}

// JoinRouteURL builds the full external gateway URL for a service route prefix,
// including gateway.routePrefix when configured (without a trailing wildcard).
func (g *Gateway) JoinRouteURL(servicePrefix string) string {
	return "http://" + g.EffectiveListen() + g.EffectiveRoutePrefix() + strings.TrimRight(servicePrefix, "/")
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
	if _, err := NormalizeGoVersion(m.GoVersion); err != nil {
		return err
	}
	if _, err := NormalizeGoModulePrefix(m.GoModulePrefix); err != nil {
		return err
	}
	if _, err := NormalizeGoProxy(m.GoProxy); err != nil {
		return err
	}
	seenModules := map[string]bool{}
	for _, raw := range m.Modules {
		mod := strings.TrimSpace(raw)
		if mod == "" {
			return locale.Errorf("modules entries must not be empty", "modules 配置项不能为空")
		}
		norm := filepath.ToSlash(filepath.Clean(mod))
		if seenModules[norm] {
			return locale.Errorf("duplicate modules entry %q", "modules 中存在重复项 %q", raw)
		}
		seenModules[norm] = true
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
	validateMW := func(name string, enabled, external bool, host, image string, port, uiPort int) error {
		if !enabled {
			return nil
		}
		if strings.ContainsAny(image, " \t\r\n") {
			return locale.Errorf("infra.%s.image %q must not contain whitespace", "infra.%s.image %q 不能包含空白字符", name, image)
		}
		if strings.ContainsAny(host, " \t\r\n") {
			return locale.Errorf("infra.%s.host %q must not contain whitespace", "infra.%s.host %q 不能包含空白字符", name, host)
		}
		if !external && strings.TrimSpace(host) != "" {
			return locale.Errorf("infra.%s.host requires external: true", "配置 infra.%s.host 需要设置 external: true", name)
		}
		if port < 0 || port > 65535 {
			return locale.Errorf("infra.%s.port: invalid port %d", "infra.%s.port：端口 %d 无效", name, port)
		}
		if uiPort < 0 || uiPort > 65535 {
			return locale.Errorf("infra.%s.uiPort: invalid port %d", "infra.%s.uiPort：端口 %d 无效", name, uiPort)
		}
		if !external {
			if err := reservePort(port, "infra."+name+".port"); err != nil {
				return err
			}
			if err := reservePort(uiPort, "infra."+name+".uiPort"); err != nil {
				return err
			}
		}
		return nil
	}
	validateUser := func(field, val string) error {
		if val != "" && strings.ContainsAny(val, " \t\r\n'\"`;") {
			return locale.Errorf("%s %q contains invalid characters", "%s %q 包含非法字符（不能含空白、引号或分号）", field, val)
		}
		return nil
	}
	if m.Infra != nil {
		if p := m.Infra.Postgres; p != nil {
			if err := validateMW("postgres", p.Enabled, p.External, p.Host, p.Image, p.Port, 0); err != nil {
				return err
			}
			if p.Enabled {
				if err := validateUser("infra.postgres.username", p.Username); err != nil {
					return err
				}
				if db := strings.TrimSpace(p.Database); db != "" && !validDatabaseName(db) {
					return locale.Errorf("infra.postgres.database %q is invalid (use letters, digits, underscores, or hyphens)", "infra.postgres.database %q 无效（仅支持字母、数字、下划线或短横线）", p.Database)
				}
			}
		}
		if my := m.Infra.MySQL; my != nil {
			if err := validateMW("mysql", my.Enabled, my.External, my.Host, my.Image, my.Port, 0); err != nil {
				return err
			}
			if my.Enabled {
				if err := validateUser("infra.mysql.username", my.Username); err != nil {
					return err
				}
				if db := strings.TrimSpace(my.Database); db != "" && !validDatabaseName(db) {
					return locale.Errorf("infra.mysql.database %q is invalid (use letters, digits, underscores, or hyphens)", "infra.mysql.database %q 无效（仅支持字母、数字、下划线或短横线）", my.Database)
				}
			}
		}
		if r := m.Infra.Redis; r != nil {
			if err := validateMW("redis", r.Enabled, r.External, r.Host, r.Image, r.Port, 0); err != nil {
				return err
			}
		}
		if mq := m.Infra.RabbitMQ; mq != nil {
			if err := validateMW("rabbitmq", mq.Enabled, mq.External, mq.Host, mq.Image, mq.Port, mq.UIPort); err != nil {
				return err
			}
			if mq.Enabled {
				if err := validateUser("infra.rabbitmq.username", mq.Username); err != nil {
					return err
				}
			}
		}
		if mi := m.Infra.MinIO; mi != nil {
			if err := validateMW("minio", mi.Enabled, mi.External, mi.Host, mi.Image, mi.Port, mi.UIPort); err != nil {
				return err
			}
			if mi.Enabled {
				if err := validateUser("infra.minio.accessKey", mi.AccessKey); err != nil {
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
		if _, err := NormalizeGatewayRoutePrefix(m.Gateway.RoutePrefix); err != nil {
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
		if err := validateServiceImageOverride("gateway.image", m.Gateway.Image); err != nil {
			return err
		}
	}
	if err := validateWorkspaceImageConfig(m.Image); err != nil {
		return err
	}
	seenRoutes := map[string]string{}
	for _, alias := range keys(m.Services) {
		switch alias {
		case "gateway", "etcd", "etcd-manager", "postgres", "mysql", "redis", "rabbitmq", "minio":
			return locale.Errorf("invalid service alias %q (reserved name)", "服务别名 %q 为保留名称", alias)
		}
		if !validName(alias) {
			return locale.Errorf("invalid service alias %q", "服务别名 %q 无效", alias)
		}
		s := m.Services[alias]
		if s.Database != "" && !validDatabaseName(s.Database) {
			return locale.Errorf("services.%s.database %q is invalid", "services.%s.database %q 无效", alias, s.Database)
		}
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
		if err := validateServiceImageOverride("services."+alias+".image", s.Image); err != nil {
			return err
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
