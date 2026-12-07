package stack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"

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
	b := g.RoutesFrom
	req := wire.Request{Key: b.Key, ConfigKind: "gateway", Discovery: g.Discovery}
	if g.Discovery == "registry" {
		registry := p.Manifest.Registry.HTTP
		req.Discovery = "etcd"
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
		purpose: "gateway route read",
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
	if g := m.Gateway; g != nil && g.Mode == "managed" && g.RoutesFrom.Type == "etcd" {
		c := p.remoteGateway()
		doc, _, err := gatewayBootstrap(root, p)
		if err != nil {
			return err
		}
		c.request.Document = doc
		if err := c.seed(ctx, root, m, r); err != nil {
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
			if err := s.remoteConfig(c).seed(ctx, root, m, r); err != nil {
				return err
			}
		}
	}
	return nil
}

func PublishStackConfig(ctx context.Context, root, alias, file string, p Plan, r EtcdRuntime, lang locale.Language, preview func(string) error) error {
	m := p.Manifest
	s, ok := m.Services[alias]
	c := m.ConfigCenter
	if !ok || c == nil || s.ConfigKey == "" {
		return fmt.Errorf("%s has no bound configuration key", alias)
	}
	if !inConfigDirectory(c.KeyPrefix, s.ConfigKey) {
		return fmt.Errorf("cannot publish %q outside configCenter.keyPrefix %q", s.ConfigKey, c.KeyPrefix)
	}
	if preview == nil {
		return errors.New("publish requires a preview")
	}
	doc, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(p.Services, func(s ServicePlan) bool { return s.Alias == alias })
	if index < 0 {
		return fmt.Errorf("missing project configuration for %s", alias)
	}
	if err := p.Services[index].remoteConfig(c).request.CheckConfig(doc); err != nil {
		return err
	}
	if err := VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	b, err := r.backend(m, c.Backend)
	if err != nil {
		return err
	}
	binding := EndpointBinding{Root: root, BackendName: c.Backend, Purpose: alias + " config publish", Key: s.ConfigKey, Backend: b, Auth: c.PublishAuth, Runtime: r}
	resp, err := binding.execute(ctx, wire.Request{Operation: "preview", Document: doc})
	if err != nil {
		return err
	}
	if err := preview(fmt.Sprintf(lang.Text("cluster %s, key %q, preview revision %d, %s", "集群 %s，配置键 %q，预览修订号 %d，%s"), b.ClusterID, s.ConfigKey, resp.Revision, diffSummary(lang, resp.Diff))); err != nil {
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
