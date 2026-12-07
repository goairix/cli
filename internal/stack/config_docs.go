package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func validateConfigDocument(doc []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return errors.New("configuration must contain a YAML mapping")
	}
	var extra yaml.Node
	if !errors.Is(dec.Decode(&extra), io.EOF) {
		return errors.New("configuration must contain exactly one YAML document")
	}
	return nil
}

// SeedStackDocuments publishes effective startup configuration before any bound container starts.
func SeedStackDocuments(ctx context.Context, root string, p Plan, r EtcdRuntime) error {
	m := p.Manifest
	if err := VerifyStackEtcd(ctx, root, m, r); err != nil {
		return err
	}
	seed := func(name, purpose, key string, read, publish Auth, doc []byte, kind string) error {
		if err := validateConfigDocument(doc); err != nil {
			return fmt.Errorf("%s: %w", purpose, err)
		}
		b, err := r.backend(m, name)
		if err != nil {
			return err
		}
		binding := EndpointBinding{Root: root, BackendName: name, Purpose: purpose, Key: key, Backend: b, Auth: read, Runtime: r}
		if b.Mode == "external" {
			inspect := wire.Request{Operation: "inspect-config", ConfigKind: kind}
			status, err := binding.execute(ctx, inspect)
			if err != nil || status.Revision != 0 {
				return err
			}
			writer := binding
			writer.Auth = publish
			if _, err := writer.execute(ctx, wire.Request{Operation: "create", Document: doc}); err != nil {
				return err
			}
			status, err = binding.execute(ctx, inspect)
			if err == nil && status.Revision == 0 {
				return fmt.Errorf("%s: key %q disappeared during initialization", purpose, key)
			}
			return err
		}
		binding.Auth = publish
		owner := m.Name + "/" + name + "/" + b.ClusterID
		_, err = binding.execute(ctx, wire.Request{Operation: "seed", Owner: owner, Document: doc, ConfigKind: kind})
		return err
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
			if err := seed(c.Backend, s.Alias+" config seed", key, c.Auth, c.PublishAuth, s.Config, "service"); err != nil {
				return err
			}
		}
	}
	if g := m.Gateway; g != nil && g.Mode == "managed" && g.RoutesFrom.Type == "etcd" {
		b := g.RoutesFrom
		doc, _, err := gatewayBootstrap(root, p)
		if err != nil {
			return err
		}
		return seed(b.Backend, "gateway config seed", b.Key, b.Auth, b.PublishAuth, doc, "gateway")
	}
	return nil
}

func PublishStackConfig(ctx context.Context, root, alias, file string, r EtcdRuntime, lang locale.Language, preview func(string) error) error {
	m, err := Load(root)
	if err != nil {
		return err
	}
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
	if err := validateConfigDocument(doc); err != nil {
		return err
	}
	if err := wire.CheckConfig("service", s.ConfigKey, doc); err != nil {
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
