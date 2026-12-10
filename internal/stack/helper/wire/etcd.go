// Package wire implements the restricted operations executed inside the consumer network.
package wire

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Request travels through stdin. It contains secrets and must never be logged.
type Request struct {
	Operation, ClusterID, Key, Owner, Protocol, ConfigKind string
	Endpoints                                              []string
	Username, Password                                     string
	CA, Document                                           []byte
	Prefix, CheckWrite                                     bool
	Revision                                               int64
	GatewayBindings                                        []GatewayBinding
	Discovery                                              string
	RegistryAuth                                           bool
	Batch                                                  []Request `json:",omitempty"`
}

type Endpoint struct {
	URL, ClusterID, Key, Purpose string
	Prefix, Found                bool
}
type Result struct {
	RoutePrefix *string `json:",omitempty"`
	Routes      map[string]RouteTarget
	Instances   []PoolInstance
	Endpoints   []Endpoint
	Document    []byte `json:",omitempty"`
	Revision    int64
	Diff        string
	Error       string
	Batch       []Result `json:",omitempty"`
}

func validate(r Request) (uint64, error) {
	expected, err := strconv.ParseUint(r.ClusterID, 16, 64)
	if err != nil || expected == 0 || r.Key == "" || len(r.Endpoints) == 0 {
		return 0, errors.New("missing key, endpoint or valid hexadecimal cluster ID")
	}
	if (r.Username == "") != (r.Password == "") {
		return 0, errors.New("incomplete etcd credentials")
	}
	switch r.Operation {
	case "routes", "route-prefix", "instances", "pool", "verify", "preview", "publish", "seed", "create", "inspect-config", "get":
	default:
		return 0, errors.New("unknown etcd operation")
	}
	if (r.Operation == "pool" || r.Operation == "instances") && (!r.Prefix || !strings.HasSuffix(r.Key, "/")) {
		return 0, errors.New("pool requires a service prefix")
	}
	if r.Operation != "instances" && r.Operation != "pool" && r.Operation != "verify" && r.Prefix {
		return 0, errors.New("documents require exact keys")
	}
	return expected, ValidateEndpointURLs(r.Endpoints, r.Username != "" || len(r.CA) > 0)
}

func ValidateEndpointURLs(endpoints []string, requireTLS bool) error {
	scheme := ""
	for i, ep := range endpoints {
		u, err := url.Parse(ep)
		if err != nil || !strings.HasPrefix(ep, u.Scheme+"://") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("invalid etcd endpoint at index %d", i)
		}
		if u.Scheme != "https" && requireTLS {
			return fmt.Errorf("%s requires TLS", u.Host)
		}
		if scheme != "" && scheme != u.Scheme {
			return fmt.Errorf("mixed HTTP and HTTPS endpoints at index %d", i)
		}
		scheme = u.Scheme
	}
	return nil
}

func Execute(ctx context.Context, r Request) (Result, error) {
	if len(r.Batch) > 0 {
		if r.Operation != "" && r.Operation != "batch" {
			return Result{}, errors.New("batch request cannot specify a single operation")
		}
		if len(r.Batch) > 128 {
			return Result{}, errors.New("batch request exceeds limit")
		}
		out := Result{Batch: make([]Result, len(r.Batch))}
		for i, item := range r.Batch {
			if len(item.Batch) > 0 {
				out.Batch[i] = Result{Error: "nested batch requests are not allowed"}
				continue
			}
			res, err := Execute(ctx, item)
			if err != nil {
				res.Error = err.Error()
			}
			out.Batch[i] = res
		}
		return out, nil
	}
	var result Result
	expected, err := validate(r)
	if err != nil {
		return result, err
	}
	var roots *x509.CertPool
	if len(r.CA) > 0 {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(r.CA) {
			return result, fmt.Errorf("%s: invalid CA certificate", r.Endpoints[0])
		}
	}
	// Retain the first verified single-endpoint connection for the transaction.
	var primary *clientv3.Client
	defer func() {
		if primary != nil {
			_ = primary.Close()
		}
	}()
	var current []byte
	for _, ep := range r.Endpoints {
		config := clientv3.Config{Endpoints: []string{ep}, Context: ctx, DialTimeout: 4 * time.Second, Username: r.Username, Password: r.Password, Logger: zap.NewNop()}
		if strings.HasPrefix(ep, "https://") {
			config.TLS = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
		}
		c, err := clientv3.New(config)
		if err != nil {
			return result, fmt.Errorf("%s: connect: %s", ep, safeError(err))
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		opts := []clientv3.OpOption{}
		if r.Prefix {
			opts = append(opts, clientv3.WithPrefix(), clientv3.WithLimit(1))
		}
		if r.Operation != "preview" && r.Operation != "routes" && r.Operation != "route-prefix" && r.Operation != "inspect-config" && r.Operation != "get" {
			opts = append(opts, clientv3.WithKeysOnly())
		}
		reply, err := c.Get(check, r.Key, opts...)
		cancel()
		if err != nil {
			_ = c.Close()
			return result, fmt.Errorf("%s: read %q: %s", ep, r.Key, safeError(err))
		}
		if reply.Header == nil || reply.Header.ClusterId != expected {
			actual := uint64(0)
			if reply.Header != nil {
				actual = reply.Header.ClusterId
			}
			_ = c.Close()
			return result, fmt.Errorf("%s: cluster ID %x, expected %x", ep, actual, expected)
		}
		result.Endpoints = append(result.Endpoints, Endpoint{URL: ep, ClusterID: fmt.Sprintf("%x", expected), Key: r.Key, Prefix: r.Prefix, Found: len(reply.Kvs) > 0})
		if r.CheckWrite {
			// etcd authorizes both branches. No key can have a negative version.
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err = c.Txn(check).If(clientv3.Compare(clientv3.Version(r.Key), "<", 0)).Then(clientv3.OpPut(r.Key, "")).Commit()
			cancel()
			if err != nil {
				_ = c.Close()
				return result, fmt.Errorf("%s: write permission on %q: %s", ep, r.Key, safeError(err))
			}
		}
		if primary == nil {
			primary = c
			if len(reply.Kvs) > 0 {
				result.Revision = reply.Kvs[0].ModRevision
				current = reply.Kvs[0].Value
			}
		} else {
			_ = c.Close()
		}
	}
	op, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	switch r.Operation {
	case "pool", "instances":
		resp, err := primary.Get(op, r.Key, clientv3.WithPrefix(), clientv3.WithLimit(257))
		if err != nil {
			return result, fmt.Errorf("pool: %s", safeError(err))
		}
		if resp.Header == nil || resp.Header.ClusterId != expected {
			return result, errors.New("pool cluster identity changed")
		}
		if resp.More || len(resp.Kvs) > 256 {
			return result, errors.New("pool exceeds the 256-instance admission limit")
		}
		for _, kv := range resp.Kvs {
			var row PoolInstance
			if r.Operation == "pool" {
				row, err = DecodePoolRecord(r.Key, string(kv.Key), kv.Value, kv.Lease)
			} else {
				row, err = DecodeInstanceRecord(r.Protocol, r.Key, string(kv.Key), kv.Value, kv.Lease)
			}
			if err != nil {
				return result, err
			}
			result.Instances = append(result.Instances, row)
		}
	case "route-prefix":
		if result.Revision != 0 {
			var prefix string
			prefix, err = GatewayRoutePrefix(current)
			if err == nil {
				result.RoutePrefix = &prefix
			}
		}
	case "routes":
		if result.Revision != 0 {
			result.Routes, err = r.RouteTargets(current)
		}
	case "preview":
		result.Diff = redactedDiff(current, r.Document)
	case "get":
		if result.Revision != 0 {
			result.Document = current
		}
	case "inspect-config":
		if result.Revision != 0 {
			err = r.CheckConfig(current)
		}
	case "create", "publish":
		if r.Operation == "create" && r.Revision != 0 {
			return result, errors.New("create requires an absent key")
		}
		resp, err := primary.Txn(op).If(revisionCheck(r.Key, r.Revision)).Then(clientv3.OpPut(r.Key, string(r.Document))).Commit()
		if err != nil {
			return result, fmt.Errorf("publish: %s", safeError(err))
		}
		if !resp.Succeeded {
			if r.Operation == "publish" {
				return result, errors.New("document revision changed; preview again")
			}
			// The concurrent winner owns the value; the caller checks it with read credentials.
			return result, nil
		}
		result.Revision = resp.Header.Revision
	case "seed":
		err = seed(op, primary, r)
	}
	return result, err
}

func safeError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline exceeded (endpoint, TLS trust or availability)"
	}
	var etcdErr interface{ Code() codes.Code }
	if errors.As(err, &etcdErr) {
		return etcdErr.Code().String()
	}
	return status.Code(err).String()
}

type PoolInstance struct {
	Key, ID, Service, Address string
	Port                      int
	Lease                     int64
}

func DecodePoolRecord(prefix, key string, data []byte, lease int64) (PoolInstance, error) {
	var rec struct {
		ID      string
		Service string `json:"service_name"`
		Host    string
		Port    int
	}
	id, ok := strings.CutPrefix(key, prefix)
	if !ok || id == "" || strings.Contains(id, "/") || lease == 0 || json.Unmarshal(data, &rec) != nil || rec.Service != path.Base(prefix) || rec.ID != id || rec.Host == "" || strings.ContainsAny(rec.Host, "/ @?#") || rec.Port < 1 || rec.Port > 65535 {
		return PoolInstance{}, errors.New("invalid HTTP registry record or lease in service pool")
	}
	host := strings.TrimSuffix(strings.TrimPrefix(rec.Host, "["), "]")
	return PoolInstance{key, id, rec.Service, net.JoinHostPort(host, strconv.Itoa(rec.Port)), rec.Port, lease}, nil
}

func DecodeInstanceRecord(protocol, prefix, key string, data []byte, lease int64) (PoolInstance, error) {
	rel, ok := strings.CutPrefix(key, prefix)
	name, id, split := strings.Cut(rel, "/")
	if !ok || !split || name == "" || name == "." || name == ".." || id == "" || strings.Contains(id, "/") || lease == 0 {
		return PoolInstance{}, errors.New("invalid registry instance key or lease")
	}
	if protocol == "http" {
		return DecodePoolRecord(prefix+name+"/", key, data, lease)
	}
	if protocol != "grpc" {
		return PoolInstance{}, errors.New("unknown registry protocol")
	}
	var rec struct {
		ID      string `json:"instance_id"`
		Service string `json:"service_name"`
		Address string
	}
	if json.Unmarshal(data, &rec) != nil || rec.ID != id || rec.Service != name {
		return PoolInstance{}, errors.New("invalid gRPC registry identity")
	}
	host, port, err := net.SplitHostPort(rec.Address)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || strings.ContainsAny(host, "/ @?#") || portErr != nil || n == 0 {
		return PoolInstance{}, errors.New("invalid gRPC registry address")
	}
	return PoolInstance{key, id, name, rec.Address, int(n), lease}, nil
}
