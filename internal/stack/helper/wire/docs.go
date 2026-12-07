package wire

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	clientv3 "go.etcd.io/etcd/client/v3"
	"gopkg.in/yaml.v3"
)

const MarkerPrefix = "/goairix/stack-init/"

func Marker(owner, key string) string {
	enc := base64.RawURLEncoding
	return MarkerPrefix + enc.EncodeToString([]byte(owner)) + "/" + enc.EncodeToString([]byte(key))
}

func revisionCheck(key string, revision int64) clientv3.Cmp {
	if revision == 0 {
		return clientv3.Compare(clientv3.Version(key), "=", 0)
	}
	return clientv3.Compare(clientv3.ModRevision(key), "=", revision)
}

func seed(ctx context.Context, c *clientv3.Client, r Request) error {
	if r.Owner == "" || strings.HasPrefix(r.Key, MarkerPrefix) {
		return errors.New("invalid seed owner or target")
	}
	marker := Marker(r.Owner, r.Key)
	for {
		snapshot, err := c.Txn(ctx).Then(clientv3.OpGet(marker), clientv3.OpGet(r.Key)).Commit()
		if err != nil {
			return fmt.Errorf("read seed state: %s", safeError(err))
		}
		marks := snapshot.Responses[0].GetResponseRange().Kvs
		docs := snapshot.Responses[1].GetResponseRange().Kvs
		var marked, revision int64
		ops := []clientv3.Op{clientv3.OpPut(marker, "2")}
		if len(docs) != 0 {
			revision = docs[0].ModRevision
		}
		if len(marks) != 0 {
			marked = marks[0].ModRevision
			if revision == 0 {
				if r.ConfigKind != "" {
					return fmt.Errorf("configuration key %q was deleted; restore its complete configuration before startup", r.Key)
				}
				return nil
			}
			// Only the original seed and its marker share a transaction revision.
			untouched := marks[0].Version == 1 && docs[0].Version == 1 && marked == revision
			if string(marks[0].Value) != "1" || !untouched || !legacyDocument(r.ConfigKind, docs[0].Value) {
				return CheckConfig(r.ConfigKind, r.Key, docs[0].Value)
			}
		} else if revision != 0 {
			if err := CheckConfig(r.ConfigKind, r.Key, docs[0].Value); err != nil {
				return err
			}
		}
		if revision == 0 || marked != 0 {
			ops = append(ops, clientv3.OpPut(r.Key, string(r.Document)))
		}
		resp, err := c.Txn(ctx).If(revisionCheck(marker, marked), revisionCheck(r.Key, revision)).Then(ops...).Commit()
		if err != nil {
			return fmt.Errorf("seed transaction: %s", safeError(err))
		}
		if resp.Succeeded {
			return nil
		}
	}
}

// v0.6.2 seeded services with the literal "{}" and gateways with a routes-only document.
func legacyDocument(kind string, data []byte) bool {
	if kind == "service" {
		return string(data) == "{}"
	}
	var doc map[string]any
	return kind == "gateway" && yaml.Unmarshal(data, &doc) == nil && len(doc) == 1 && doc["routes"] != nil
}

// CheckConfig rejects legacy overlays that cannot bootstrap a service by themselves.
func CheckConfig(kind, key string, data []byte) error {
	if kind == "" {
		return nil
	}
	var doc map[string]any
	if yaml.Unmarshal(data, &doc) == nil {
		if kind == "service" {
			app, _ := doc["app"].(map[string]any)
			if name, _ := app["name"].(string); name != "" {
				return nil
			}
		} else if doc["server"] != nil && doc["discovery"] != nil && doc["routes"] != nil {
			return nil
		}
	}
	return fmt.Errorf("%s key %q needs a complete configuration before startup; merge your existing values and publish the complete YAML", kind, key)
}

// Summarize top-level changes without printing arbitrary configuration keys or values.
func redactedDiff(before, after []byte) string {
	if bytes.Equal(before, after) {
		return "identical bytes"
	}
	var oldDoc, newDoc map[string]any
	if yaml.Unmarshal(before, &oldDoc) != nil || yaml.Unmarshal(after, &newDoc) != nil {
		return fmt.Sprintf("document changed (%d -> %d bytes)", len(before), len(after))
	}
	var added, changed, removed int
	for key, value := range newDoc {
		prior, ok := oldDoc[key]
		if !ok {
			added++
		} else if !reflect.DeepEqual(prior, value) {
			changed++
		}
	}
	for key := range oldDoc {
		if _, ok := newDoc[key]; !ok {
			removed++
		}
	}
	return fmt.Sprintf("%d top-level fields added, %d changed, %d removed (%d -> %d bytes)", added, changed, removed, len(before), len(after))
}

type RouteTarget struct {
	Prefix      string `yaml:"prefix"`
	Service     string `yaml:"service"`
	StripPrefix bool   `yaml:"strip_prefix"`
}

// RouteTargets never returns the full gateway document, which may contain credentials.
func RouteTargets(doc []byte) (map[string]RouteTarget, error) {
	var cfg struct {
		Routes []RouteTarget `yaml:"routes"`
	}
	d := yaml.NewDecoder(bytes.NewReader(doc))
	if err := d.Decode(&cfg); err != nil || cfg.Routes == nil {
		return nil, errors.New("invalid gateway routes document")
	}
	if err := d.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected exactly one gateway routes document")
	}
	byPrefix := make(map[string]RouteTarget, len(cfg.Routes))
	for _, r := range cfg.Routes {
		if !strings.HasPrefix(r.Prefix, "/") || r.Service == "" {
			return nil, errors.New("invalid route prefix or service")
		}
		if _, ok := byPrefix[r.Prefix]; ok {
			return nil, errors.New("duplicate gateway route prefix")
		}
		byPrefix[r.Prefix] = r
	}
	return byPrefix, nil
}
