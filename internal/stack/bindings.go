package stack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/scaffold"
	"gopkg.in/yaml.v3"
)

// decodeDocument accepts exactly one mapping; a second document would silently change the deployment contract.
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
	keys := strings.Split(path, ".")
	for _, key := range keys[:len(keys)-1] {
		if doc[key] == nil {
			doc[key] = map[string]any{}
		}
		next, ok := doc[key].(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %s must be a mapping", path, key)
		}
		doc = next
	}
	doc[keys[len(keys)-1]] = value
	return nil
}

func backendURLs(m Manifest, name string) []string {
	b := m.Backends[name]
	if b.Mode == "external" {
		return b.Endpoints
	}
	var urls []string
	for i := 1; i <= b.Members; i++ {
		urls = append(urls, fmt.Sprintf("http://etcd-%s-%d:2379", name, i))
	}
	return urls
}

// Viper matches configuration keys case-insensitively and ignores empty environment values.
func clearBackendAuth(doc map[string]any, group, section string) {
	for k, v := range doc {
		if !strings.EqualFold(k, group) {
			continue
		}
		groups, _ := v.(map[string]any)
		for sub, settings := range groups {
			if !strings.EqualFold(sub, section) {
				continue
			}
			fields, _ := settings.(map[string]any)
			for field := range fields {
				if strings.EqualFold(field, "username") || strings.EqualFold(field, "password") {
					fields[field] = ""
				}
			}
		}
	}
}

func (s *ServicePlan) bindBackend(root string, m Manifest, name string, auth Auth, env string) error {
	b := m.Backends[name]
	if auth == (Auth{}) {
		auth = b.Auth
	}
	if auth != (Auth{}) {
		for target, src := range map[string]string{env + "_USERNAME": auth.UsernameEnv, env + "_PASSWORD": auth.PasswordEnv} {
			s.SecretRefs[target] = src
			s.Environment[target] = "${" + src + ":?}"
		}
	} else {
		s.Environment[env+"_USERNAME"] = ""
		s.Environment[env+"_PASSWORD"] = ""
	}
	if path := b.TLS.CAFile; path != "" {
		abs, err := filepath.Abs(servicePath(root, path))
		if err != nil {
			return err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 || strings.ContainsAny(abs, ":\n") {
			return errors.New("invalid CA file")
		}
		mount := abs + ":/etc/goairix/certs/" + name + ".crt:ro"
		for _, existing := range s.Volumes {
			if existing == mount {
				return nil
			}
		}
		s.Volumes = append(s.Volumes, mount)
		s.Environment["SSL_CERT_DIR"] = "/etc/goairix/certs:/etc/ssl/certs"
	}
	return nil
}

func (s *ServicePlan) listen(p scaffold.Project, doc map[string]any, proto, component string) (bool, int, error) {
	if !p.Has(component) {
		return false, 0, nil
	}
	path := "server." + proto
	enabled, ok := at(doc, path+".enabled").(bool)
	if !ok {
		return false, 0, fmt.Errorf("%s.enabled must be a boolean", path)
	}
	port, _ := at(doc, path+".port").(int)
	if enabled && (port < 1 || port > 65535) {
		return false, 0, fmt.Errorf("invalid %s.port", path)
	}
	env := "SERVER_" + strings.ToUpper(proto)
	s.Environment[env+"_ENABLED"] = strconv.FormatBool(enabled)
	if enabled {
		if err := put(doc, path+".host", "0.0.0.0"); err != nil {
			return false, 0, err
		}
		s.Environment[env+"_HOST"] = "0.0.0.0"
		s.Environment[env+"_PORT"] = strconv.Itoa(port)
	}
	return enabled, port, nil
}

func (s *ServicePlan) resolveBindings(root string, m Manifest, p scaffold.Project, doc map[string]any) error {
	env := s.Environment
	binding := s.Binding
	wantHTTP := binding.HTTP != nil && binding.HTTP.Route != nil
	wantsGateway := wantHTTP && m.Gateway.Discovery == "registry"
	if binding.HTTP != nil && !s.HTTPEnabled {
		return errors.New("HTTP binding requires the http component and an enabled listener")
	}
	if wantsGateway && !p.Has("gateway") {
		return errors.New("gateway registration requires goairix add gateway")
	}
	if p.Has("gateway") {
		env["GATEWAY_ENABLED"] = strconv.FormatBool(wantsGateway)
		if err := put(doc, "gateway.enabled", wantsGateway); err != nil {
			return err
		}
	}
	if wantsGateway {
		clearBackendAuth(doc, "gateway", "etcd")
		b := m.Registry.HTTP
		urls := backendURLs(m, b.Backend)
		if err := put(doc, "gateway.etcd.endpoints", urls); err != nil {
			return err
		}
		if err := put(doc, "gateway.etcd.prefix", b.Prefix); err != nil {
			return err
		}
		env["GATEWAY_TYPE"] = "etcd"
		env["GATEWAY_ETCD_ENDPOINTS"] = strings.Join(urls, ",")
		env["GATEWAY_ETCD_PREFIX"] = b.Prefix
		if err := s.bindBackend(root, m, b.Backend, b.Auth, "GATEWAY_ETCD"); err != nil {
			return err
		}
		if m.Gateway.Mode == "external" {
			if m.Network == nil || m.Network.External == "" {
				return errors.New("external registry gateway requires network.external")
			}
			if m.Backends[b.Backend].Mode != "external" {
				return errors.New("external gateway requires its reachable external HTTP registry")
			}
			if m.Gateway.Pools[s.Name] == "" {
				return fmt.Errorf("gateway.pools requires dedicated or join for %s", s.Name)
			}
		}
	} else if wantHTTP && m.Gateway.Mode == "external" && binding.HTTP.Publish == "" {
		return errors.New("external static gateway requires http.publish")
	}
	reg := binding.GRPC != nil && binding.GRPC.Register
	if reg && (!s.GRPCEnabled || !p.Has("registry")) {
		return errors.New("gRPC publication requires an enabled grpc-server and goairix add registry")
	}
	discover := false
	targets, _ := at(doc, "grpc_client.targets").(map[string]any)
	for _, name := range keys(binding.GRPCClients) {
		t := binding.GRPCClients[name]
		if !p.Has("grpc-client") || targets[name] == nil {
			return fmt.Errorf("gRPC client target %q must already exist in a grpc-client project", name)
		}
		if strings.ContainsAny(name, ".\n") || name == "" {
			return fmt.Errorf("invalid gRPC target name %q", name)
		}
		item := map[string]any{"mode": t.Mode, "address": t.Address, "service_name": t.ServiceName}
		switch t.Mode {
		case "discovery":
			if t.ServiceName == "" || strings.ContainsAny(t.ServiceName, "/ \n") || t.Address != "" {
				return fmt.Errorf("invalid discovery target %s", name)
			}
			discover = true
		case "fixed":
			h, _, e := net.SplitHostPort(t.Address)
			if e != nil || h == "" || !checkSocket(t.Address) || t.ServiceName != "" {
				return fmt.Errorf("invalid fixed target %s", name)
			}
		default:
			return fmt.Errorf("invalid target mode %q", t.Mode)
		}
		targets[name] = item
		for field, v := range item {
			env["GRPC_CLIENT_TARGETS_"+strings.ToUpper(name+"_"+field)] = fmt.Sprint(v)
		}
	}
	if p.Has("registry") {
		env["GRPC_ETCD_ENABLED"] = strconv.FormatBool(reg)
		if err := put(doc, "etcd.grpc.enabled", reg); err != nil {
			return err
		}
	}
	if reg || discover {
		clearBackendAuth(doc, "etcd", "grpc")
		if !p.Has("registry") || m.Registry == nil || m.Registry.GRPC == nil {
			return errors.New("gRPC discovery requires registry component and registry.grpc binding")
		}
		b := m.Registry.GRPC
		urls := backendURLs(m, b.Backend)
		addr := strings.Join(urls, ",")
		secure := strings.HasPrefix(urls[0], "https://")
		for _, u := range urls {
			if strings.HasPrefix(u, "https://") != secure {
				return errors.New("mixed gRPC etcd TLS settings")
			}
		}
		for key, v := range map[string]any{"addr": addr, "key_prefix": b.Prefix, "tls": secure} {
			if err := put(doc, "etcd.grpc."+key, v); err != nil {
				return err
			}
		}
		env["GRPC_ETCD_ADDR"] = addr
		env["GRPC_ETCD_PREFIX"] = b.Prefix
		env["GRPC_ETCD_TLS"] = strconv.FormatBool(secure)
		auth := b.Auth
		if !reg && b.ReadAuth != (Auth{}) {
			auth = b.ReadAuth
		}
		if err := s.bindBackend(root, m, b.Backend, auth, "GRPC_ETCD"); err != nil {
			return err
		}
	}
	if binding.ConfigKey != "" {
		clearBackendAuth(doc, "config_center", "etcd")
		if !p.Has("config-center") {
			return errors.New("remote configuration requires goairix add config-center")
		}
		b := m.ConfigCenter
		urls := backendURLs(m, b.Backend)
		for k, v := range map[string]any{"type": "etcd", "etcd.endpoints": urls, "etcd.key": binding.ConfigKey} {
			if err := put(doc, "config_center."+k, v); err != nil {
				return err
			}
		}
		env["CONFIG_CENTER_TYPE"] = "etcd"
		env["CONFIG_CENTER_ETCD_ENDPOINTS"] = strings.Join(urls, ",")
		env["CONFIG_CENTER_ETCD_KEY"] = binding.ConfigKey
		if err := s.bindBackend(root, m, b.Backend, b.Auth, "CONFIG_CENTER_ETCD"); err != nil {
			return err
		}
	} else if p.Has("config-center") {
		env["CONFIG_CENTER_TYPE"] = "static"
		if err := put(doc, "config_center.type", "static"); err != nil {
			return err
		}
	}
	return nil
}

func resolveService(root, alias string, b Service, m Manifest) (ServicePlan, error) {
	s := ServicePlan{Alias: alias, Binding: b, Environment: map[string]string{}, SecretRefs: map[string]string{}}
	path, err := canonicalPath(servicePath(root, b.Path))
	if err != nil {
		return s, err
	}
	stackPath, err := canonicalPath(root)
	if err != nil {
		return s, err
	}
	if overlaps(stackPath, path) {
		return s, errors.New("service path overlaps stack")
	}
	s.Path = path
	dir, err := os.OpenRoot(path)
	if err != nil {
		return s, err
	}
	defer func() { _ = dir.Close() }()
	p, err := scaffold.ReadProject(dir)
	if err != nil {
		return s, err
	}
	s.Module = p.Module
	file := b.ConfigFile
	if file == "" {
		file = "configs/config.yaml"
	}
	data, err := regularFile(dir, file)
	if err != nil {
		return s, err
	}
	err = prepareBindings(root, p, data, &s, m)
	return s, err
}

// previewBindings validates a future project entirely from its embedded, selected template files.
func previewBindings(root string, p scaffold.Project, b Service, m Manifest) error {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	files, err := pack.Render(p)
	if err != nil {
		return err
	}
	if m.Services == nil {
		m.Services = map[string]Service{}
	}
	m.Services[p.Name] = b
	defer delete(m.Services, p.Name)
	if err = m.Validate(); err != nil {
		return err
	}
	if err = ValidateManifestKeyUses(m); err != nil {
		return err
	}
	s := ServicePlan{Alias: p.Name, Binding: b, Environment: map[string]string{}, SecretRefs: map[string]string{}}
	file := b.ConfigFile
	if file == "" {
		file = "configs/config.yaml"
	}
	return prepareBindings(root, p, files[file].Data, &s, m)
}

// Viper Sub retains the parent path. Generated services also set that section as their
// environment prefix, so AutomaticEnv checks e.g. SERVER_SERVER_HTTP_HOST before BindEnv.
func (s *ServicePlan) pinSectionEnvironment() {
	env := s.Environment
	for _, key := range keys(env) {
		var auto string
		switch {
		case key == "APP_NAME":
			auto = "APP_" + key
		case strings.HasPrefix(key, "SERVER_"):
			auto = "SERVER_" + key
		case strings.HasPrefix(key, "GATEWAY_"):
			auto = "GATEWAY_" + key
		case strings.HasPrefix(key, "GRPC_CLIENT_"):
			auto = "GRPC_CLIENT_" + key
		case strings.HasPrefix(key, "GRPC_ETCD_"):
			field := strings.TrimPrefix(key, "GRPC_ETCD_")
			if field == "PREFIX" {
				field = "KEY_PREFIX"
			}
			auto = "ETCD_ETCD_GRPC_" + field
		}
		if auto != "" {
			env[auto] = env[key]
			if ref, ok := s.SecretRefs[key]; ok {
				s.SecretRefs[auto] = ref
			}
		}
	}
}

func prepareBindings(root string, p scaffold.Project, data []byte, s *ServicePlan, m Manifest) error {
	b := s.Binding
	doc, err := decodeDocument(data)
	if err != nil {
		return err
	}
	s.Name, _ = at(doc, "app.name").(string)
	if !validName(s.Name) {
		return errors.New("expected a valid app.name in service configuration")
	}
	s.Environment["APP_NAME"] = s.Name
	s.HTTPEnabled, s.HTTPPort, err = s.listen(p, doc, "http", "http")
	if err != nil {
		return err
	}
	s.GRPCEnabled, s.GRPCPort, err = s.listen(p, doc, "grpc", "grpc-server")
	if err != nil {
		return err
	}
	if err = s.resolveBindings(root, m, p, doc); err != nil {
		return err
	}
	s.pinSectionEnvironment()
	if b.EnvFile != "" {
		dir, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		defer func() { _ = dir.Close() }()
		data, err := regularFile(dir, b.EnvFile)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			name, value, found := strings.Cut(line, "=")
			if !found || !validEnvName.MatchString(name) {
				return fmt.Errorf("%s: expected raw NAME=value", b.EnvFile)
			}
			if expected, ok := s.Environment[name]; ok && value != expected {
				return fmt.Errorf("%s: %s conflicts with the stack binding", b.EnvFile, name)
			}
		}
	}
	s.Config, err = yaml.Marshal(doc)
	return err
}
