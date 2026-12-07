package wire

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"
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
				return r.CheckConfig(docs[0].Value)
			}
		} else if revision != 0 {
			if err := r.CheckConfig(docs[0].Value); err != nil {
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

// GatewayBinding contains only the route and optional static address owned by the stack.
type GatewayBinding struct {
	RouteTarget
	Host string
	Port int
}

// configMapping follows the consumer's case-insensitive YAML keys and rejects ambiguous spellings.
func configMapping(data []byte) (map[string]any, error) {
	var doc map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil || doc == nil || !errors.Is(dec.Decode(new(yaml.Node)), io.EOF) {
		return nil, errors.New("expected one YAML mapping")
	}
	if !normalizeKeys(doc) {
		return nil, errors.New("ambiguous YAML field names")
	}
	return doc, nil
}

// GatewayRoutePrefix projects the public path only. Gateway YAML can contain credentials.
func GatewayRoutePrefix(data []byte) (string, error) {
	doc, err := configMapping(data)
	if err != nil {
		return "", err
	}
	server, ok := doc["server"].(map[string]any)
	if !ok {
		return "", errors.New("missing gateway server configuration")
	}
	if server["route_prefix"] == nil {
		return "", nil
	}
	value, ok := server["route_prefix"].(string)
	if !ok {
		return "", errors.New("invalid gateway route prefix")
	}
	return CleanGatewayRoutePrefix(value)
}

func CleanGatewayRoutePrefix(raw string) (string, error) {
	// Match the gateway's EffectiveRoutePrefix normalization.
	prefix := strings.TrimRight(raw, "/")
	if prefix == "" {
		return "", nil
	}
	u, err := url.ParseRequestURI(prefix)
	if err != nil || !strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "\\%?#") || u.Path != prefix || path.Clean(prefix) != prefix {
		return "", errors.New("invalid gateway route prefix")
	}
	return prefix, nil
}

func normalizeKeys(v any) bool {
	switch value := v.(type) {
	case map[string]any:
		for key, field := range value {
			lower := strings.ToLower(key)
			if lower != key {
				if _, ok := value[lower]; ok {
					return false
				}
				delete(value, key)
				value[lower] = field
			}
			if !normalizeKeys(field) {
				return false
			}
		}
	case []any:
		for _, item := range value {
			if !normalizeKeys(item) {
				return false
			}
		}
	}
	return true
}

// CheckConfig validates remote documents without disclosing their contents to the host.
func (r Request) CheckConfig(data []byte) error {
	if r.ConfigKind == "" {
		return nil
	}
	doc, err := configMapping(data)
	incomplete := fmt.Errorf("%s key %q needs a complete configuration", r.ConfigKind, r.Key)
	if err != nil {
		return fmt.Errorf("%w: %w", incomplete, err)
	}
	if r.ConfigKind == "gateway" {
		if _, err := r.gatewayRoutes(doc); err != nil {
			return fmt.Errorf("%w: %w", incomplete, err)
		}
		return nil
	}
	expected, err := configMapping(r.Document)
	if err != nil || len(expected) == 0 {
		return fmt.Errorf("%w: missing project configuration for comparison", incomplete)
	}
	app, _ := doc["app"].(map[string]any)
	if name, _ := app["name"].(string); name == "" {
		return fmt.Errorf("%w: missing app.name", incomplete)
	}
	if field := incompatibleField(expected, doc, ""); field != "" {
		return fmt.Errorf("%w: missing or incompatible field %s", incomplete, field)
	}
	return nil
}

func (r Request) gatewayRoutes(doc map[string]any) (map[string]RouteTarget, error) {
	if server, present := doc["server"]; present || r.ConfigKind == "gateway" {
		if _, ok := server.(map[string]any); !ok {
			return nil, errors.New("expected server mapping")
		}
	}
	discovery, _ := doc["discovery"].(map[string]any)
	routes, err := routeTargets(doc["routes"])
	if discovery == nil || err != nil {
		return nil, errors.New("expected discovery and valid routes")
	}
	mode, _ := discovery["type"].(string)
	if mode != r.Discovery && r.Discovery != "" {
		return nil, fmt.Errorf("expected discovery.type %q", r.Discovery)
	}
	var services map[string]any
	switch mode {
	case "static":
		static, _ := discovery["static"].(map[string]any)
		services, _ = static["services"].(map[string]any)
		// An empty list survives Viper decoding for a gateway with no upstreams.
		empty, ok := static["services"].([]any)
		if len(services) == 0 && (!ok || len(empty) != 0) {
			return nil, errors.New("expected discovery.static.services")
		}
	case "etcd":
		registry, _ := discovery["etcd"].(map[string]any)
		endpoints, _ := registry["endpoints"].([]any)
		prefix, _ := registry["prefix"].(string)
		if len(endpoints) == 0 || prefix == "" {
			return nil, errors.New("expected discovery.etcd.endpoints and discovery.etcd.prefix")
		}
		if r.RegistryAuth && (registry["username"] == nil || registry["password"] == nil) {
			return nil, errors.New("expected discovery.etcd.username and discovery.etcd.password for registry authentication")
		}
	default:
		return nil, errors.New("expected static or etcd discovery.type")
	}
	for _, want := range r.GatewayBindings {
		if got, ok := routes[want.Prefix]; !ok || got != want.RouteTarget {
			return nil, fmt.Errorf("routes must bind %q to %q with strip_prefix=%t", want.Prefix, want.Service, want.StripPrefix)
		}
		if want.Host != "" && !matchesUpstream(services[strings.ToLower(want.Service)], want) {
			return nil, fmt.Errorf("discovery.static.services.%s must route to %s:%d", want.Service, want.Host, want.Port)
		}
	}
	return routes, nil
}

func matchesUpstream(value any, want GatewayBinding) bool {
	upstreams, _ := value.([]any)
	found := false
	for _, value := range upstreams {
		upstream, _ := value.(map[string]any)
		if upstream["host"] == want.Host {
			port, err := strconv.Atoi(fmt.Sprint(upstream["port"]))
			if err != nil || port != want.Port {
				return false
			}
			found = true
		}
	}
	return found
}

// Require project sections. Nested options may be supplied by application defaults or selected per environment.
func incompatibleField(expected, actual map[string]any, prefix string) string {
	for _, key := range slices.Sorted(maps.Keys(expected)) {
		path := prefix + key
		value, ok := actual[key]
		if !ok {
			if prefix == "" {
				return path
			}
			continue
		}
		switch sample := expected[key].(type) {
		case map[string]any:
			nested, ok := value.(map[string]any)
			if !ok {
				return path
			}
			if field := incompatibleField(sample, nested, path+"."); field != "" {
				return field
			}
		case []any:
			if _, ok := value.([]any); !ok {
				return path
			}
		case nil:
		default:
			switch value.(type) {
			case nil, map[string]any, map[any]any, []any:
				return path
			}
		}
	}
	return ""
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
func (r Request) RouteTargets(doc []byte) (map[string]RouteTarget, error) {
	cfg, err := configMapping(doc)
	if err != nil {
		return nil, err
	}
	return r.gatewayRoutes(cfg)
}

func routeTargets(raw any) (map[string]RouteTarget, error) {
	routes, ok := raw.([]any)
	if !ok {
		return nil, errors.New("invalid gateway routes document")
	}
	byPrefix := make(map[string]RouteTarget, len(routes))
	for _, item := range routes {
		fields, _ := item.(map[string]any)
		var r RouteTarget
		r.Prefix, _ = fields["prefix"].(string)
		r.Service, _ = fields["service"].(string)
		if strip := fields["strip_prefix"]; strip != nil {
			var err error
			r.StripPrefix, err = strconv.ParseBool(fmt.Sprint(strip))
			if err != nil {
				return nil, errors.New("invalid route strip_prefix")
			}
		}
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
