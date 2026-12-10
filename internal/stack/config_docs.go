package stack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

// remoteConfig binds validation and initialization to the same document and reader.
type remoteConfig struct {
	backend, purpose string
	read, publish    Auth
	request          wire.Request
}

func (s ServicePlan) remoteConfig(c *ConfigCenter) remoteConfig {
	return remoteConfig{
		backend: c.Backend,
		purpose: s.Alias + " config read",
		read:    c.Auth,
		publish: c.PublishAuth,
		request: wire.Request{Key: s.Binding.ConfigKey, Document: s.Config, ConfigKind: "service"},
	}
}

func (p Plan) remoteGateway() remoteConfig {
	g := p.Manifest.Gateway
	b := g.ConfigFrom
	req := wire.Request{Key: b.Key, ConfigKind: "gateway", Discovery: g.discoveryType()}
	if req.Discovery == "etcd" {
		registry := p.Manifest.Registry.HTTP
		req.RegistryAuth = registry.ReadAuth != (Auth{}) || registry.Auth != (Auth{}) || p.Manifest.Backends[registry.Backend].Auth != (Auth{})
	}
	for _, s := range p.Services {
		h := s.Binding.HTTP
		if s.PendingClone || h == nil || h.Route == nil {
			continue
		}
		binding := wire.GatewayBinding{RouteTarget: wire.RouteTarget{
			Prefix:      h.Route.Prefix,
			Service:     s.Name,
			StripPrefix: h.Route.StripPrefix,
		}}
		if g.Discovery == "static" {
			binding.Host, binding.Port = s.Alias, s.HTTPPort
		}
		req.GatewayBindings = append(req.GatewayBindings, binding)
	}
	return remoteConfig{
		backend: b.Backend,
		purpose: gatewayConfigRead,
		read:    b.Auth,
		publish: b.PublishAuth,
		request: req,
	}
}

func (c remoteConfig) reader(root string, m Manifest, r EtcdRuntime) (EndpointBinding, error) {
	b, err := r.backend(m, c.backend)
	return EndpointBinding{
		Root:        root,
		BackendName: c.backend,
		Purpose:     c.purpose,
		Key:         c.request.Key,
		Backend:     b,
		Auth:        c.read,
		Runtime:     r,
	}, err
}

func (c remoteConfig) inspect(ctx context.Context, reader EndpointBinding, required bool) (bool, error) {
	req := c.request
	req.Operation = "inspect-config"
	result, err := reader.execute(ctx, req)
	if err == nil && required && result.Revision == 0 {
		err = fmt.Errorf("%s: configuration key %q is missing; restore its complete configuration", reader.Purpose, req.Key)
	}
	return result.Revision != 0, err
}

func (c remoteConfig) seed(ctx context.Context, root string, m Manifest, r EtcdRuntime) error {
	req := c.request
	if err := req.CheckConfig(req.Document); err != nil {
		return err
	}
	reader, err := c.reader(root, m, r)
	if err != nil {
		return err
	}
	writer := reader
	writer.Auth = c.publish
	writer.Purpose = c.purpose + " (initialize)"
	if reader.Backend.Mode == "external" {
		if found, err := c.inspect(ctx, reader, false); err != nil || found {
			return err
		}
		req.Operation = "create"
	} else {
		req.Operation, req.Owner = "seed", m.Name+"/"+c.backend+"/"+reader.Backend.ClusterID
	}
	if _, err := writer.execute(ctx, req); err != nil {
		return err
	}
	_, err = c.inspect(ctx, reader, true)
	return err
}

// SeedStackDocuments publishes effective startup configuration before any bound container starts.
func SeedStackDocuments(ctx context.Context, root string, p Plan, r EtcdRuntime) error {
	m := p.Manifest
	if err := VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	seed := func(target string, c remoteConfig) error {
		if err := c.seed(ctx, root, m, r); err != nil {
			return locale.Errorf(
				"%[1]s configuration at %[2]q: %[3]w\nTo repair this document, run goairix stack config render %[1]s --out <file> with a new file. Merge your existing settings into it, then run goairix stack config publish %[1]s --file <file> and goairix stack up.",
				"%[1]s 的配置键 %[2]q：%[3]w\n如需修复该配置，请运行 goairix stack config render %[1]s --out <file> 生成新文件，将现有配置的修改合并到该文件，再运行 goairix stack config publish %[1]s --file <file> 和 goairix stack up。",
				target, c.request.Key, err)
		}
		return nil
	}
	if g := m.Gateway; g != nil && g.Mode == "managed" && g.ConfigFrom.Type == "etcd" {
		c := p.remoteGateway()
		doc, _, err := gatewayBootstrap(root, p)
		if err != nil {
			return err
		}
		c.request.Document = doc
		if err := seed("gateway", c); err != nil {
			return err
		}
	}
	if c := m.ConfigCenter; c != nil {
		for _, s := range p.Services {
			key := s.Binding.ConfigKey
			if key == "" {
				continue
			}
			if !inConfigDirectory(c.KeyPrefix, key) {
				return fmt.Errorf("%s: cannot initialize key %q outside %q", s.Alias, key, c.KeyPrefix)
			}
			if err := seed(s.Alias, s.remoteConfig(c)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p Plan) configService(alias string) (ServicePlan, error) {
	for _, s := range p.Services {
		if s.Alias == alias {
			if s.PendingClone {
				return ServicePlan{}, locale.Errorf("service %s checkout is missing at %s", "缺少服务 %s 的源码目录 %s", alias, s.Path)
			}
			return s, nil
		}
	}
	if alias == "gateway" && p.Manifest.Gateway != nil && p.Manifest.Gateway.Mode == "external" {
		return ServicePlan{}, locale.Errorf("the external gateway configuration is managed by its operator", "外部网关配置由其运营方管理")
	}
	return ServicePlan{}, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
}

// A document needs only its own checkout and, for a gateway, its routed upstreams.
func configSources(root string, m Manifest, target string) (Manifest, error) {
	sources := Manifest{Services: map[string]Service{}}
	var declared Plan
	if g := m.Gateway; g != nil && g.Mode == "managed" {
		path, err := canonicalPath(servicePath(root, g.source().Path))
		if err != nil {
			return sources, err
		}
		declared.Services = append(declared.Services, ServicePlan{Alias: "gateway", Path: path})
		if target == "gateway" {
			sources.Gateway = g
		}
	}
	for _, alias := range keys(m.Services) {
		b := m.Services[alias]
		path, err := canonicalPath(servicePath(root, b.Path))
		if err != nil {
			return sources, err
		}
		if err := declared.addService(ServicePlan{Alias: alias, Path: path, Binding: b}); err != nil {
			return sources, err
		}
		if alias == target || sources.Gateway != nil && b.HTTP != nil && b.HTTP.Route != nil {
			sources.Services[alias] = b
		}
	}
	return sources, nil
}

// RenderConfig exports the same complete document used for startup, without initializing the stack.
func RenderConfig(root, alias, file string) error {
	m, err := Load(root)
	if err != nil {
		return err
	}
	sources, err := configSources(root, m, alias)
	if err != nil {
		return err
	}
	p, err := buildPlanForSources(root, m, sources, resolveService)
	if err != nil {
		return err
	}
	var doc []byte
	if alias == "gateway" && p.gateway != nil {
		if p.gateway.PendingClone {
			return locale.Errorf("gateway checkout is missing at %s; clone it before rendering", "缺少网关源码目录 %s，请先克隆再渲染", p.gateway.Path)
		}
		doc, _, err = gatewayBootstrap(root, p)
		if err != nil {
			return err
		}
	} else {
		s, err := p.configService(alias)
		if err != nil {
			return err
		}
		doc = s.Config
	}

	path := servicePath(root, file)
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return replaceFile(dir, filepath.Base(path), nil, doc, 0600)
}

func (p Plan) publishTarget(alias string) (remoteConfig, error) {
	m := p.Manifest
	if g := m.Gateway; alias == "gateway" && g != nil && g.Mode == "managed" {
		if g.ConfigFrom.Type != "etcd" {
			return remoteConfig{}, locale.Errorf("managed gateway has no etcd configuration key", "托管网关未绑定 etcd 配置键")
		}
		for _, s := range p.Services {
			if s.PendingClone && s.Binding.HTTP != nil && s.Binding.HTTP.Route != nil {
				return remoteConfig{}, locale.Errorf("cannot validate gateway route %s until service %s is checked out", "需要先克隆服务 %[2]s，才能验证网关路由 %[1]s", s.Binding.HTTP.Route.Prefix, s.Alias)
			}
		}
		return p.remoteGateway(), nil
	}
	s, err := p.configService(alias)
	if err != nil {
		return remoteConfig{}, err
	}
	c := m.ConfigCenter
	key := m.Services[alias].ConfigKey
	if c == nil || key == "" || key != s.Binding.ConfigKey {
		return remoteConfig{}, locale.Errorf("service %s has no matching configKey", "服务 %s 未绑定匹配的 configKey", alias)
	}
	if !inConfigDirectory(c.KeyPrefix, key) {
		return remoteConfig{}, fmt.Errorf("cannot publish %q outside configCenter.keyPrefix %q", key, c.KeyPrefix)
	}
	return s.remoteConfig(c), nil
}

func (target remoteConfig) diffFile(ctx context.Context, root, alias, file string, m Manifest, r EtcdRuntime, lang locale.Language, out io.Writer) error {
	doc, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := target.request.CheckConfig(doc); err != nil {
		return err
	}
	if err := VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	binding, err := target.reader(root, m, r)
	if err != nil {
		return err
	}
	binding.Purpose = alias + " config diff"
	resp, err := binding.execute(ctx, wire.Request{Operation: "preview", Document: doc})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, lang.Text("cluster %s, key %q, remote revision %d, %s\n", "集群 %s，配置键 %q，远端修订号 %d，%s\n"),
		binding.Backend.ClusterID, binding.Key, resp.Revision, diffSummary(lang, resp.Diff))
	return err
}

func readRemoteConfigTarget(m Manifest, alias string) (remoteConfig, error) {
	if alias == "gateway" {
		g := m.Gateway
		if g == nil || g.ConfigFrom.Type != "etcd" {
			return remoteConfig{}, locale.Errorf("gateway has no etcd configuration key", "网关未绑定 etcd 配置键")
		}
		b := g.ConfigFrom
		return remoteConfig{
			backend: b.Backend,
			purpose: gatewayConfigRead,
			read:    b.Auth,
			request: wire.Request{Key: b.Key, ConfigKind: "gateway"},
		}, nil
	}
	svc, ok := m.Services[alias]
	if !ok {
		return remoteConfig{}, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
	}
	c := m.ConfigCenter
	if c == nil || svc.ConfigKey == "" {
		return remoteConfig{}, locale.Errorf("service %s has no matching configKey", "服务 %s 未绑定匹配的 configKey", alias)
	}
	return remoteConfig{
		backend: c.Backend,
		purpose: alias + " config read",
		read:    c.Auth,
		request: wire.Request{Key: svc.ConfigKey, ConfigKind: "service"},
	}, nil
}

func getStackConfig(ctx context.Context, root, alias, outFile string, force bool, m Manifest, r EtcdRuntime, out io.Writer) error {
	target, err := readRemoteConfigTarget(m, alias)
	if err != nil {
		return err
	}
	binding, err := target.reader(root, m, r)
	if err != nil {
		return err
	}
	resp, err := binding.execute(ctx, wire.Request{Operation: "get"})
	if err != nil {
		return err
	}
	if resp.Revision == 0 {
		return locale.Errorf("%s configuration key %q is absent in etcd", "%s 的配置键 %q 在 etcd 中不存在", alias, binding.Key)
	}
	if outFile == "" {
		_, err = out.Write(resp.Document)
		return err
	}
	path := servicePath(root, outFile)
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	base := filepath.Base(path)
	var before []byte
	if force {
		existing, err := regularFile(dir, base)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			before = existing
		}
	}
	return replaceFile(dir, base, before, resp.Document, 0600)
}

func PublishStackConfig(ctx context.Context, root, alias, file string, p Plan, r EtcdRuntime, lang locale.Language, preview func(string) error) error {
	target, err := p.publishTarget(alias)
	if err != nil {
		return err
	}
	return target.publishFile(ctx, root, alias, file, p.Manifest, r, lang, preview)
}

func (target remoteConfig) publishFile(ctx context.Context, root, alias, file string, m Manifest, r EtcdRuntime, lang locale.Language, preview func(string) error) error {
	if preview == nil {
		return errors.New("publish requires a preview")
	}
	doc, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := target.request.CheckConfig(doc); err != nil {
		return err
	}
	if err := VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	binding, err := target.reader(root, m, r)
	if err != nil {
		return err
	}
	binding.Auth = target.publish
	binding.Purpose = alias + " config publish"
	resp, err := binding.execute(ctx, wire.Request{Operation: "preview", Document: doc})
	if err != nil {
		return err
	}
	if err := preview(fmt.Sprintf(lang.Text("cluster %s, key %q, preview revision %d, %s", "集群 %s，配置键 %q，预览修订号 %d，%s"), binding.Backend.ClusterID, binding.Key, resp.Revision, diffSummary(lang, resp.Diff))); err != nil {
		return err
	}
	current, err := Load(root)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, m) {
		return errors.New("stack bindings changed; preview again")
	}
	if err := VerifyStackEtcd(ctx, root, current, r); err != nil {
		return err
	}
	_, err = binding.execute(ctx, wire.Request{Operation: "publish", Revision: resp.Revision, Document: doc})
	return err
}

// Existing helper images return a redacted summary in one of three wire formats.
func diffSummary(lang locale.Language, diff string) string {
	if lang != locale.Chinese {
		return diff
	}
	if diff == "identical bytes" {
		return "内容相同"
	}
	var added, changed, removed, before, after int
	const fields = "%d top-level fields added, %d changed, %d removed (%d -> %d bytes)"
	if _, err := fmt.Sscanf(diff, fields, &added, &changed, &removed, &before, &after); err == nil {
		return fmt.Sprintf("顶层字段新增 %d 个、修改 %d 个、移除 %d 个（%d → %d 字节）", added, changed, removed, before, after)
	}
	if _, err := fmt.Sscanf(diff, "document changed (%d -> %d bytes)", &before, &after); err == nil {
		return fmt.Sprintf("文档已更改（%d → %d 字节）", before, after)
	}
	return "无法解析变更摘要"
}
