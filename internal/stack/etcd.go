package stack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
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
//   - If the key does not exist (or is empty/comment-only) in etcd, it initializes the key with baseline data.
//   - If the key already exists in etcd, it recursively compares YAML keys (case-insensitively) and ONLY adds
//     keys that exist in the local baseline but are missing from etcd; existing keys and values in etcd are
//     never modified. Updates use etcd CAS transactions so concurrent etcd-manager edits are never overwritten.
func syncEtcdConfig(ctx context.Context, endpoint, key string, baseline []byte) error {
	return syncEtcdConfigWithOptions(ctx, endpoint, key, baseline, false)
}

// syncGatewayEtcdConfig applies the same additive baseline sync as syncEtcdConfig and additionally
// appends any new gateway route entries (by route `name`) that do not yet exist in etcd's `routes`
// list, while leaving all existing gateway routes and their middleware/auth settings untouched.
func syncGatewayEtcdConfig(ctx context.Context, endpoint, key string, baseline []byte) error {
	return syncEtcdConfigWithOptions(ctx, endpoint, key, baseline, true)
}

func syncEtcdConfigWithOptions(ctx context.Context, endpoint, key string, baseline []byte, mergeNamedRoutes bool) error {
	opCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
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

	const maxCASAttempts = 3
	for range maxCASAttempts {
		resp, err := cli.Get(opCtx, key)
		if err != nil {
			return fmt.Errorf("read etcd key %s: %w", key, err)
		}
		if len(resp.Kvs) == 0 {
			txnResp, err := cli.Txn(opCtx).
				If(clientv3.Compare(clientv3.CreateRevision(key), "=", 0)).
				Then(clientv3.OpPut(key, string(baseline))).
				Commit()
			if err != nil {
				return fmt.Errorf("initialize etcd key %s: %w", key, err)
			}
			if txnResp.Succeeded {
				return nil
			}
			continue
		}

		kv := resp.Kvs[0]
		merged, changed, err := mergeMissingEtcdYAMLWithOptions(kv.Value, baseline, mergeNamedRoutes)
		if err != nil {
			return fmt.Errorf("merge baseline config into etcd key %s: %w", key, err)
		}
		if !changed {
			return nil
		}
		txnResp, err := cli.Txn(opCtx).
			If(clientv3.Compare(clientv3.ModRevision(key), "=", kv.ModRevision)).
			Then(clientv3.OpPut(key, string(merged))).
			Commit()
		if err != nil {
			return fmt.Errorf("sync missing keys to etcd key %s: %w", key, err)
		}
		if txnResp.Succeeded {
			return nil
		}
	}
	return fmt.Errorf("sync etcd key %s: concurrent modification conflict after %d attempts", key, maxCASAttempts)
}

// mergeMissingEtcdYAML merges keys present in baseline into existing without modifying any key
// already present in existing. It preserves comments, ordering, and formatting of existing YAML.
// Returns changed=false when existing already contains every key in baseline.
func mergeMissingEtcdYAML(existing, baseline []byte) ([]byte, bool, error) {
	return mergeMissingEtcdYAMLWithOptions(existing, baseline, false)
}

func mergeMissingEtcdYAMLWithOptions(existing, baseline []byte, mergeNamedRoutes bool) ([]byte, bool, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return baseline, true, nil
	}
	var dstDoc, srcDoc yaml.Node
	if err := yaml.Unmarshal(existing, &dstDoc); err != nil {
		return nil, false, fmt.Errorf("parse existing etcd YAML: %w", err)
	}
	// Treat comment-only or empty YAML documents in etcd as uninitialized.
	if dstDoc.Kind == 0 || (dstDoc.Kind == yaml.DocumentNode && len(dstDoc.Content) == 0) {
		return baseline, true, nil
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
	if !mergeMissingMappingNodes(dstMap, srcMap, mergeNamedRoutes) {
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

func mergeMissingMappingNodes(dst, src *yaml.Node, mergeNamedRoutes bool) bool {
	existing := make(map[string]*yaml.Node, len(dst.Content)/2)
	for i := 0; i+1 < len(dst.Content); i += 2 {
		existing[strings.ToLower(dst.Content[i].Value)] = dst.Content[i+1]
	}
	changed := false
	for i := 0; i+1 < len(src.Content); i += 2 {
		sk, sv := src.Content[i], src.Content[i+1]
		normKey := strings.ToLower(sk.Value)
		dv, ok := existing[normKey]
		if !ok {
			if dst.Style == yaml.FlowStyle {
				dst.Style = 0
			}
			dst.Content = append(dst.Content, cloneYAMLNode(sk), cloneYAMLNode(sv))
			existing[normKey] = dst.Content[len(dst.Content)-1]
			changed = true
			continue
		}
		if dv.Kind == yaml.MappingNode && sv.Kind == yaml.MappingNode {
			if mergeMissingMappingNodes(dv, sv, false) {
				changed = true
			}
			continue
		}
		if mergeNamedRoutes && normKey == "routes" && dv.Kind == yaml.SequenceNode && sv.Kind == yaml.SequenceNode {
			if mergeMissingNamedSequenceItems(dv, sv) {
				changed = true
			}
		}
	}
	return changed
}

// mergeMissingNamedSequenceItems appends mapping entries from src whose `name` field is not
// already present in dst, leaving every existing entry in dst untouched.
func mergeMissingNamedSequenceItems(dst, src *yaml.Node) bool {
	seen := make(map[string]bool, len(dst.Content))
	for _, item := range dst.Content {
		if name := yamlMappingStringField(item, "name"); name != "" {
			seen[name] = true
		}
	}
	changed := false
	for _, item := range src.Content {
		name := yamlMappingStringField(item, "name")
		if name == "" || seen[name] {
			continue
		}
		if dst.Style == yaml.FlowStyle {
			dst.Style = 0
		}
		dst.Content = append(dst.Content, cloneYAMLNode(item))
		seen[name] = true
		changed = true
	}
	return changed
}

func yamlMappingStringField(node *yaml.Node, field string) string {
	if node == nil || node.Kind != yaml.MappingNode {
		return ""
	}
	want := strings.ToLower(field)
	for i := 0; i+1 < len(node.Content); i += 2 {
		if strings.ToLower(node.Content[i].Value) == want && node.Content[i+1].Kind == yaml.ScalarNode {
			return strings.TrimSpace(node.Content[i+1].Value)
		}
	}
	return ""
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
