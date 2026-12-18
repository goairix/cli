package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

func waitEtcdReady(ctx context.Context, endpoint string) error {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := pingEtcd(ctx, endpoint); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return locale.Errorf("local etcd at %s did not become ready: %v", "本地 etcd（%s）未能在超时时间内就绪：%v", endpoint, lastErr)
}

func pingEtcd(ctx context.Context, endpoint string) error {
	if !tcpReachable(endpoint) {
		return errors.New("etcd port unreachable")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 2 * time.Second,
		Logger:      zap.NewNop(),
	})
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	_, err = cli.Status(dialCtx, endpoint)
	return err
}

// syncEtcdConfig treats local synthesized YAML as a baseline rather than overwriting etcd:
//   - If the key does not exist (or is empty) in etcd, it initializes the key with baseline data.
//   - If the key already exists in etcd, it recursively compares YAML keys and ONLY adds keys
//     that exist in the local baseline but are missing from etcd; existing keys and values in
//     etcd are never modified. If no keys are missing, etcd is left untouched (no Put).
func syncEtcdConfig(ctx context.Context, endpoint, key string, baseline []byte) error {
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 3 * time.Second,
		Logger:      zap.NewNop(),
	})
	if err != nil {
		return fmt.Errorf("connect local etcd %s: %w", endpoint, err)
	}
	defer func() { _ = cli.Close() }()

	resp, err := cli.Get(opCtx, key)
	if err != nil {
		return fmt.Errorf("read etcd key %s: %w", key, err)
	}
	if len(resp.Kvs) == 0 || len(bytes.TrimSpace(resp.Kvs[0].Value)) == 0 {
		if _, err := cli.Put(opCtx, key, string(baseline)); err != nil {
			return fmt.Errorf("initialize etcd key %s: %w", key, err)
		}
		return nil
	}

	merged, changed, err := mergeMissingEtcdYAML(resp.Kvs[0].Value, baseline)
	if err != nil {
		return fmt.Errorf("merge baseline config into etcd key %s: %w", key, err)
	}
	if !changed {
		return nil
	}
	if _, err := cli.Put(opCtx, key, string(merged)); err != nil {
		return fmt.Errorf("sync missing keys to etcd key %s: %w", key, err)
	}
	return nil
}

// mergeMissingEtcdYAML merges keys present in baseline into existing without modifying any key
// already present in existing. It preserves comments, ordering, and formatting of existing YAML.
// Returns changed=false when existing already contains every key in baseline.
func mergeMissingEtcdYAML(existing, baseline []byte) ([]byte, bool, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return baseline, true, nil
	}
	var dstDoc, srcDoc yaml.Node
	if err := yaml.Unmarshal(existing, &dstDoc); err != nil {
		return nil, false, fmt.Errorf("parse existing etcd YAML: %w", err)
	}
	if err := yaml.Unmarshal(baseline, &srcDoc); err != nil {
		return nil, false, fmt.Errorf("parse local baseline YAML: %w", err)
	}
	dstMap := documentMapping(&dstDoc)
	srcMap := documentMapping(&srcDoc)
	if dstMap == nil {
		return nil, false, errors.New("existing etcd YAML root must be a mapping")
	}
	if srcMap == nil {
		return nil, false, nil
	}
	if !mergeMissingMappingNodes(dstMap, srcMap) {
		return existing, false, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&dstDoc); err != nil {
		return nil, false, err
	}
	if err := enc.Close(); err != nil {
		return nil, false, err
	}
	return buf.Bytes(), true, nil
}

func documentMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		if doc.Content[0].Kind == yaml.MappingNode {
			return doc.Content[0]
		}
		return nil
	}
	if doc.Kind == yaml.MappingNode {
		return doc
	}
	return nil
}

func mergeMissingMappingNodes(dst, src *yaml.Node) bool {
	existing := make(map[string]*yaml.Node, len(dst.Content)/2)
	for i := 0; i+1 < len(dst.Content); i += 2 {
		existing[dst.Content[i].Value] = dst.Content[i+1]
	}
	changed := false
	for i := 0; i+1 < len(src.Content); i += 2 {
		sk, sv := src.Content[i], src.Content[i+1]
		dv, ok := existing[sk.Value]
		if !ok {
			if dst.Style == yaml.FlowStyle {
				dst.Style = 0
			}
			dst.Content = append(dst.Content, cloneYAMLNode(sk), cloneYAMLNode(sv))
			existing[sk.Value] = dst.Content[len(dst.Content)-1]
			changed = true
			continue
		}
		if dv.Kind == yaml.MappingNode && sv.Kind == yaml.MappingNode {
			if mergeMissingMappingNodes(dv, sv) {
				changed = true
			}
		}
	}
	return changed
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			cp.Content[i] = cloneYAMLNode(child)
		}
	}
	return &cp
}
