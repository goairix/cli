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

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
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
		return locale.Errorf("HTTP binding requires the http component and an enabled listener", "HTTP 绑定需要 http 组件和已启用的监听器")
	}
	if wantsGateway && !p.Has("gateway") {
		return locale.Errorf("gateway registration requires goairix add gateway", "网关注册需要先执行 goairix add gateway")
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
				return locale.Errorf("external registry gateway requires network.external", "使用注册中心的外部网关需要 network.external")
			}
			if m.Backends[b.Backend].Mode != "external" {
				return locale.Errorf("external gateway requires its reachable external HTTP registry", "外部网关需要可访问的外部 HTTP 注册中心")
			}
			if m.Gateway.Pools[s.Name] == "" {
				return locale.Errorf("gateway.pools requires dedicated or join for %s", "请为 %s 在 gateway.pools 中选择 dedicated 或 join", s.Name)
			}
		}
	} else if wantHTTP && m.Gateway.Mode == "external" && binding.HTTP.Publish == "" {
		return locale.Errorf("external static gateway requires http.publish", "静态外部网关需要 http.publish")
	}
	reg := binding.GRPC != nil && binding.GRPC.Register
	if reg && (!s.GRPCEnabled || !p.Has("registry")) {
		return locale.Errorf("gRPC publication requires an enabled grpc-server and goairix add registry", "注册 gRPC 服务需要启用 grpc-server 并执行 goairix add registry")
	}
	discover := false
	targets, _ := at(doc, "grpc_client.targets").(map[string]any)
	for _, name := range keys(binding.GRPCClients) {
		t := binding.GRPCClients[name]
		if !p.Has("grpc-client") || targets[name] == nil {
			return locale.Errorf("gRPC client target %q must already exist in a grpc-client project", "目标 %q 必须已在启用 grpc-client 的项目中配置", name)
		}
		if strings.ContainsAny(name, ".\n") || name == "" {
			return locale.Errorf("invalid gRPC target name %q", "gRPC 目标名 %q 无效", name)
		}
		item := map[string]any{"mode": t.Mode, "address": t.Address, "service_name": t.ServiceName}
		switch t.Mode {
		case "discovery":
			if t.ServiceName == "" || strings.ContainsAny(t.ServiceName, "/ \n") || t.Address != "" {
				return locale.Errorf("invalid discovery target %s", "服务发现目标 %s 无效", name)
			}
			discover = true
		case "fixed":
			h, _, e := net.SplitHostPort(t.Address)
			if e != nil || h == "" || !checkSocket(t.Address) || t.ServiceName != "" {
				return locale.Errorf("invalid fixed target %s", "固定地址目标 %s 无效", name)
			}
		default:
			return locale.Errorf("invalid target mode %q", "目标模式 %q 无效，请选择 fixed 或 discovery", t.Mode)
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
			return locale.Errorf("gRPC discovery requires registry component and registry.grpc binding", "gRPC 服务发现需要 registry 组件和 registry.grpc 绑定")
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
		env["CONFIG_CENTER_TYPE"] = "etcd"
		env["CONFIG_CENTER_ETCD_ENDPOINTS"] = strings.Join(urls, ",")
		env["CONFIG_CENTER_ETCD_KEY"] = binding.ConfigKey
		env["GOAIRIX_CONFIG_STATUS_FILE"] = configStatusFile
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
	if _, err := serviceRelativePath(stackPath, path); err != nil {
		return s, err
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
	if err := prepareBindings(root, p, data, &s, m); err != nil {
		return s, err
	}
	if err := checkPlanBuild(s); err != nil {
		return s, fmt.Errorf("build: %w", err)
	}
	return s, nil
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
	if b.SeedFile != "" {
		data, err := os.ReadFile(servicePath(root, b.SeedFile))
		if err != nil {
			return fmt.Errorf("seedFile: %w", err)
		}
		seed, err := decodeDocument(data)
		if err != nil {
			return fmt.Errorf("seedFile: %w", err)
		}
		if err := overlayConfig(doc, seed); err != nil {
			return fmt.Errorf("seedFile: %w", err)
		}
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
	return s.setConfig(doc)
}

// The loader opens a local YAML file before reading the remote document. Keep only optional dial settings there.
func (s *ServicePlan) setConfig(doc map[string]any) error {
	if s.Environment["CONFIG_CENTER_TYPE"] == "etcd" {
		if err := normalizeConfigKeys(doc, "config_center"); err != nil {
			return err
		}
		center, _ := doc["config_center"].(map[string]any)
		if err := normalizeConfigKeys(center, "etcd"); err != nil {
			return err
		}
		dial, _ := center["etcd"].(map[string]any)
		bootstrap := map[string]any{}
		for _, key := range []string{"timeout", "allow_insecure_auth"} {
			if err := normalizeConfigKeys(dial, key); err != nil {
				return err
			}
			if value, ok := dial[key]; ok {
				if err := put(bootstrap, "config_center.etcd."+key, value); err != nil {
					return err
				}
			}
		}
		var err error
		s.Bootstrap, err = yaml.Marshal(bootstrap)
		if err != nil {
			return err
		}
		delete(doc, "config_center")
	}
	var err error
	s.Config, err = yaml.Marshal(doc)
	return err
}

func (s *ServicePlan) mountedConfig() []byte {
	if s.Bootstrap != nil {
		return s.Bootstrap
	}
	return s.Config
}
