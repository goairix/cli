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

	"gopkg.in/yaml.v3"
)

const ManifestFile = "goairix.stack.yaml"

// Manifest contains the portable inputs for one local deployment.
type Manifest struct {
	SchemaVersion int                `yaml:"schemaVersion"`
	Name          string             `yaml:"name"`
	Backends      map[string]Backend `yaml:"backends,omitempty"`
	ConfigCenter  *ConfigCenter      `yaml:"configCenter,omitempty"`
	Registry      *Registry          `yaml:"registry,omitempty"`
	Gateway       *Gateway           `yaml:"gateway,omitempty"`
	Network       *Network           `yaml:"network,omitempty"`
	Services      map[string]Service `yaml:"services,omitempty"`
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
	Mode       string            `yaml:"mode"`
	Listen     string            `yaml:"listen,omitempty"`
	BaseURL    string            `yaml:"baseURL,omitempty"`
	RoutesFrom RoutesFrom        `yaml:"routesFrom"`
	Discovery  string            `yaml:"discovery"`
	Pools      map[string]string `yaml:"pools,omitempty"`
}

type RoutesFrom struct {
	File    string `yaml:"file,omitempty"`
	Type    string `yaml:"type"`
	Backend string `yaml:"backend,omitempty"`
	Key     string `yaml:"key,omitempty"`
	Auth    Auth   `yaml:"auth,omitempty"`
}

// Service binds a checked-out project to the selected deployment resources.
type Service struct {
	Path        string                `yaml:"path"`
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
		return m, fmt.Errorf("%s must contain one YAML document", ManifestFile)
	}
	return m, m.Validate()
}

func validName(name string) bool { return len(name) <= 63 && validStackName.MatchString(name) }

func checkAuth(a Auth) error {
	if a == (Auth{}) {
		return nil
	}
	if !validEnvName.MatchString(a.UsernameEnv) || !validEnvName.MatchString(a.PasswordEnv) {
		return errors.New("usernameEnv and passwordEnv must name environment variables")
	}
	return nil
}

func checkWebURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func checkBackend(b Backend) error {
	if b.Driver != "etcd" {
		return fmt.Errorf("unsupported backend driver %q", b.Driver)
	}
	switch b.Mode {
	case "managed":
		if b.Members != 1 && b.Members != 3 {
			return errors.New("managed etcd members must be 1 or 3")
		}
		if b.ClusterID != "" || len(b.Endpoints) > 0 || b.Auth != (Auth{}) || b.TLS != (TLS{}) {
			return errors.New("external connection settings on managed etcd")
		}
	case "external":
		id, err := strconv.ParseUint(b.ClusterID, 16, 64)
		if err != nil || id == 0 || len(b.Endpoints) == 0 || b.Members != 0 {
			return errors.New("external etcd needs endpoints and a hexadecimal clusterID, without members")
		}
		for _, ep := range b.Endpoints {
			if !checkWebURL(ep) {
				return errors.New("expected an HTTP(S) etcd endpoint without credentials or query")
			}
		}
		return checkAuth(b.Auth)
	default:
		return errors.New("backend mode must be external or managed")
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
		return fmt.Errorf("unknown backend %q", backend)
	}
	if location == "" {
		return errors.New("empty etcd key or prefix")
	}
	return checkAuth(a)
}

// Validate checks cross-references before planning or creating resources.
func (m Manifest) Validate() error {
	if m.SchemaVersion != 1 || !validName(m.Name) {
		return errors.New("stack requires schemaVersion 1 and a lowercase project name")
	}
	for _, key := range keys(m.Backends) {
		if !validName(key) {
			return fmt.Errorf("invalid backend name %q", key)
		}
		if err := checkBackend(m.Backends[key]); err != nil {
			return fmt.Errorf("backends.%s: %w", key, err)
		}
	}
	if c := m.ConfigCenter; c != nil {
		if err := m.checkBinding(c.Backend, c.KeyPrefix, c.Auth); err != nil {
			return fmt.Errorf("configCenter: %w", err)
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
					return fmt.Errorf("registry: %w", err)
				}
			}
		}
	}
	if g := m.Gateway; g != nil {
		switch g.Mode {
		case "external":
			if !checkWebURL(g.BaseURL) || g.Listen != "" {
				return errors.New("external gateway needs baseURL and cannot own a listener")
			}
		case "managed":
			if !checkSocket(g.Listen) || g.BaseURL != "" {
				return errors.New("managed gateway needs a listen address")
			}
		default:
			return errors.New("invalid gateway mode")
		}
		switch g.Discovery {
		case "registry":
			if m.Registry == nil || m.Registry.HTTP == nil {
				return errors.New("gateway discovery requires registry.http")
			}
		case "static":
		default:
			return errors.New("gateway discovery must be registry or static")
		}
		r := g.RoutesFrom
		if r.File != "" && (r.Type != "file" || g.Mode != "external" || !filepath.IsLocal(r.File)) {
			return errors.New("routesFrom.file must be a stack-relative external gateway route file")
		}
		switch r.Type {
		case "file":
			if r.Backend != "" || r.Key != "" || r.Auth != (Auth{}) {
				return errors.New("file routes cannot bind etcd")
			}
		case "etcd":
			if err := m.checkBinding(r.Backend, r.Key, r.Auth); err != nil {
				return fmt.Errorf("routesFrom: %w", err)
			}
		default:
			return errors.New("routesFrom.type must be file or etcd")
		}
		for _, pool := range g.Pools {
			if pool != "dedicated" && pool != "join" {
				return errors.New("gateway pool must be dedicated or join")
			}
		}
	}
	for _, a := range keys(m.Services) {
		s := m.Services[a]
		if !validName(a) || s.Path == "" {
			return fmt.Errorf("invalid service name or path %q", a)
		}
		if s.ConfigKey != "" && m.ConfigCenter == nil || s.SeedFile != "" && s.ConfigKey == "" {
			return fmt.Errorf("%s: configKey requires configCenter; seedFile requires configKey", a)
		}
		if s.GRPC != nil && s.GRPC.Register && (m.Registry == nil || m.Registry.GRPC == nil) {
			return fmt.Errorf("%s: missing registry.grpc", a)
		}
		if h := s.HTTP; h != nil {
			if h.Probe != nil && !validRouteProbe(h.Route, h.Probe) {
				return fmt.Errorf("%s: invalid read-only route probe", a)
			}
			if h.Route != nil && (m.Gateway == nil || !strings.HasPrefix(h.Route.Prefix, "/")) {
				return fmt.Errorf("%s: route requires gateway and absolute prefix", a)
			}
			if h.Publish != "" && !checkSocket(h.Publish) {
				return fmt.Errorf("%s: invalid http.publish", a)
			}
		}
	}
	return nil
}
