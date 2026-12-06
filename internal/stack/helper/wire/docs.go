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
		// Read both keys at the same revision without fetching document contents.
		snapshot, err := c.Txn(ctx).Then(clientv3.OpGet(marker, clientv3.WithKeysOnly()), clientv3.OpGet(r.Key, clientv3.WithKeysOnly())).Commit()
		if err != nil {
			return fmt.Errorf("read seed state: %s", safeError(err))
		}
		if len(snapshot.Responses[0].GetResponseRange().Kvs) > 0 {
			return nil
		}
		kvs := snapshot.Responses[1].GetResponseRange().Kvs
		revision := int64(0)
		ops := []clientv3.Op{clientv3.OpPut(marker, "1")}
		if len(kvs) == 0 {
			ops = append(ops, clientv3.OpPut(r.Key, string(r.Document)))
		} else {
			revision = kvs[0].ModRevision
		}
		resp, err := c.Txn(ctx).If(revisionCheck(marker, 0), revisionCheck(r.Key, revision)).Then(ops...).Commit()
		if err != nil {
			return fmt.Errorf("seed transaction: %s", safeError(err))
		}
		if resp.Succeeded {
			return nil
		}
	}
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
