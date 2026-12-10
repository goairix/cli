package stack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

//go:embed helper/main.go helper/probe.go helper/wire/*.go helper/Dockerfile helper/helper.mod helper/helper.sum
var etcdHelperFiles embed.FS

const gatewayConfigRead = "gateway config read"

// v0.6.2 used this helper to create the seed markers upgraded by stack up.
const legacySeedHelper = "9ba165aa345947ffd3d5e74e765ef8b5e3ee1a76e89dd7dcdd2ff5fa447f8813"

// v0.6.3 projected routes without validating the complete external gateway document.
const legacyRouteHelper = "3f1524a84b36eb6bd06406fd43f41714170a5f11f86baec5226189bc05c50081"

// This helper validated gateway documents without checking the external discovery mode.
const legacyDiscoveryHelper = "f2c28e3a9de772c7b8c35eaa0bc1284f2a6d7219975141625503c7042677eb8d"

// v0.8.1 helper before adding config get, batch queries, and lightweight TCP probing.
const legacyV081Helper = "cbb178c519755725a5a8c3c69810441af280e69ea3edfbe65a98d4ad12d31a09"

func compatibleHelper(locked string) bool {
	return locked == "" || locked == legacySeedHelper || locked == legacyRouteHelper || locked == legacyDiscoveryHelper || locked == legacyV081Helper || locked == EtcdHelperDigest()
}

// EtcdHelperDigest identifies the complete embedded build context for the stack lock.
func EtcdHelperDigest() string {
	h := sha256.New()
	_ = fs.WalkDir(etcdHelperFiles, "helper", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			data, err := etcdHelperFiles.ReadFile(name)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(data))
			_, _ = h.Write(data)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}

func extractEtcdHelper(dir string) error {
	return fs.WalkDir(etcdHelperFiles, "helper", func(src string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(src, "helper/")
		if src == "helper" {
			return nil
		}
		switch rel {
		case "helper.mod":
			rel = "go.mod"
		case "helper.sum":
			rel = "go.sum"
		}
		dest := filepath.Join(dir, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.Mkdir(dest, 0700)
		}
		data, err := etcdHelperFiles.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, data, 0600)
	})
}

const helperKeyLabel = "io.goairix.helper.key"

func etcdHelperKey(builder string) string {
	return digest([]byte(EtcdHelperDigest() + "\n" + builder))
}

func etcdHelperImageTag(key string) string {
	return "goairix-local/etcd-helper:" + key[:16]
}

// BuildEtcdHelper builds exclusively from embedded inputs and a locked builder,
// reusing a previously built local image whose inputs and builder digest match.
func BuildEtcdHelper(ctx context.Context, builder string) (string, error) {
	if !lockedDigest.MatchString(builder) {
		return "", errors.New("etcd helper requires a locked builder digest")
	}
	key := etcdHelperKey(builder)
	tag := etcdHelperImageTag(key)
	if raw, err := docker(ctx, "image", "inspect", "--format", `{{.Id}} {{index .Config.Labels "`+helperKeyLabel+`"}}`, tag); err == nil {
		id, label, ok := strings.Cut(raw, " ")
		if ok && id != "" && label == key {
			return id, nil
		}
	}
	dir, err := os.MkdirTemp("", "goairix-etcd-helper-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := extractEtcdHelper(dir); err != nil {
		return "", err
	}
	idFile := filepath.Join(dir, ".image-id")
	cmd := exec.CommandContext(ctx, "docker", "build", "--iidfile", idFile, "--label", helperKeyLabel+"="+key, "-t", tag, "--build-arg", "BUILDER="+builder, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build etcd helper: %w: %s", err, strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(idFile)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	return docker(ctx, "image", "inspect", "--format", "{{.Id}}", id)
}

type EtcdRuntime struct {
	Network, HelperImage string
	// Networks optionally selects a specific consumer network by purpose or backend.
	Networks map[string]string
	// Backends supplies observed identity and endpoints for managed clusters.
	Backends map[string]Backend
}

type EndpointBinding struct {
	Root, BackendName, Purpose, Key string
	Backend                         Backend
	Auth                            Auth
	Prefix, CheckWrite              bool
	Runtime                         EtcdRuntime
}

func (r EtcdRuntime) backend(m Manifest, name string) (Backend, error) {
	b, ok := m.Backends[name]
	if !ok {
		return b, fmt.Errorf("unknown etcd backend %q", name)
	}
	if b.Mode == "managed" {
		observed := r.Backends[name]
		if len(observed.Endpoints) == 0 || observed.ClusterID == "" {
			return b, fmt.Errorf("managed backend %s lacks verified endpoints and cluster identity", name)
		}
		b.Endpoints, b.ClusterID = observed.Endpoints, observed.ClusterID
	}
	return b, nil
}

func (b EndpointBinding) prepareRequest(req wire.Request) (string, string, wire.Request, error) {
	r := b.Runtime
	net := r.Network
	if v := r.Networks[b.Purpose]; v != "" {
		net = v
	} else if b.Purpose == gatewayConfigRead && r.Networks["gateway route read"] != "" {
		// The observer in v0.6.3 histories stored the external gateway network under this name.
		net = r.Networks["gateway route read"]
	} else if v := r.Networks[b.BackendName]; v != "" {
		net = v
	}
	if net == "" || r.HelperImage == "" {
		return "", "", req, fmt.Errorf("%s requires a verified Docker network and helper image", b.Purpose)
	}
	req.Endpoints, req.ClusterID, req.Key, req.Prefix, req.CheckWrite = b.Backend.Endpoints, b.Backend.ClusterID, b.Key, b.Prefix, b.CheckWrite
	a := b.Auth
	if a == (Auth{}) {
		a = b.Backend.Auth
	}
	if err := wire.ValidateEndpointURLs(b.Backend.Endpoints, a != (Auth{}) || b.Backend.TLS.CAFile != ""); err != nil {
		return "", "", req, fmt.Errorf("%s: %w", b.Purpose, err)
	}
	if a != (Auth{}) {
		req.Username = os.Getenv(a.UsernameEnv)
		req.Password = os.Getenv(a.PasswordEnv)
		if req.Username == "" {
			return "", "", req, fmt.Errorf("%s: missing credential %s", b.Purpose, a.UsernameEnv)
		}
		if req.Password == "" {
			return "", "", req, fmt.Errorf("%s: missing credential %s", b.Purpose, a.PasswordEnv)
		}
	}
	if file := b.Backend.TLS.CAFile; file != "" {
		if !filepath.IsAbs(file) {
			file = filepath.Join(b.Root, file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return "", "", req, fmt.Errorf("%s CA: %w", b.Purpose, err)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return "", "", req, fmt.Errorf("%s: empty CA file", b.Purpose)
		}
		req.CA = data
	}
	return net, r.HelperImage, req, nil
}

func runHelperRequest(ctx context.Context, net, helperImage, purpose string, req wire.Request) (wire.Result, error) {
	var res wire.Result
	data, err := json.Marshal(req)
	if err != nil {
		return res, err
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--network", net, "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", helperImage)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return res, fmt.Errorf("%s: Docker network helper failed: %w", purpose, err)
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return res, fmt.Errorf("%s: invalid helper reply", purpose)
	}
	if res.Error != "" {
		return res, fmt.Errorf("%s: %s", purpose, res.Error)
	}
	return res, nil
}

func (b EndpointBinding) execute(ctx context.Context, req wire.Request) (wire.Result, error) {
	net, helperImage, prepared, err := b.prepareRequest(req)
	if err != nil {
		return wire.Result{}, err
	}
	return runHelperRequest(ctx, net, helperImage, b.Purpose, prepared)
}

func executeBatch(ctx context.Context, bindings []EndpointBinding, reqs []wire.Request) ([]wire.Result, error) {
	if len(bindings) != len(reqs) {
		return nil, errors.New("mismatched batch bindings and requests")
	}
	results := make([]wire.Result, len(bindings))
	if len(bindings) == 0 {
		return results, nil
	}
	type groupKey struct{ net, image string }
	type item struct {
		index   int
		purpose string
		req     wire.Request
	}
	var order []groupKey
	groups := map[groupKey][]item{}
	for i, b := range bindings {
		net, img, prepared, err := b.prepareRequest(reqs[i])
		if err != nil {
			return nil, err
		}
		k := groupKey{net, img}
		if _, exists := groups[k]; !exists {
			order = append(order, k)
		}
		groups[k] = append(groups[k], item{index: i, purpose: b.Purpose, req: prepared})
	}
	for _, k := range order {
		items := groups[k]
		if len(items) == 1 {
			res, err := runHelperRequest(ctx, k.net, k.image, items[0].purpose, items[0].req)
			if err != nil {
				return nil, err
			}
			results[items[0].index] = res
			continue
		}
		batchReqs := make([]wire.Request, len(items))
		for i, it := range items {
			batchReqs[i] = it.req
		}
		resp, err := runHelperRequest(ctx, k.net, k.image, items[0].purpose, wire.Request{Operation: "batch", Batch: batchReqs})
		if err != nil {
			return nil, err
		}
		if len(resp.Batch) != len(items) {
			return nil, fmt.Errorf("%s: incomplete batch helper reply", items[0].purpose)
		}
		for i, it := range items {
			sub := resp.Batch[i]
			if sub.Error != "" {
				return nil, fmt.Errorf("%s: %s", it.purpose, sub.Error)
			}
			results[it.index] = sub
		}
	}
	return results, nil
}

func VerifyEndpoints(ctx context.Context, b EndpointBinding) ([]wire.Endpoint, error) {
	resp, err := b.execute(ctx, wire.Request{Operation: "verify"})
	for i := range resp.Endpoints {
		resp.Endpoints[i].Purpose = b.Purpose
	}
	return resp.Endpoints, err
}

func VerifyStackEtcd(ctx context.Context, root string, m Manifest, r EtcdRuntime) error {
	return verifyStackEtcd(ctx, root, m, r, false)
}

func VerifyExternalStackEtcd(ctx context.Context, root string, m Manifest, r EtcdRuntime) error {
	return verifyStackEtcd(ctx, root, m, r, true)
}

func verifyStackEtcd(ctx context.Context, root string, m Manifest, r EtcdRuntime, externalOnly bool) error {
	ids := map[string]string{}
	if externalOnly {
		for name, b := range m.Backends {
			if b.Mode == "managed" {
				ids[name] = "managed:" + name
			}
		}
	}
	var bindings []EndpointBinding
	var reqs []wire.Request
	enqueue := func(backend, purpose, key string, a Auth, prefix, write bool) error {
		if externalOnly && m.Backends[backend].Mode == "managed" {
			return nil
		}
		b, err := r.backend(m, backend)
		if err != nil {
			return err
		}
		bindings = append(bindings, EndpointBinding{Root: root, BackendName: backend, Purpose: purpose, Key: key, Backend: b, Auth: a, Prefix: prefix, CheckWrite: write, Runtime: r})
		reqs = append(reqs, wire.Request{Operation: "verify"})
		return nil
	}
	for _, alias := range keys(m.Services) {
		s := m.Services[alias]
		if c := m.ConfigCenter; c != nil && s.ConfigKey != "" {
			if err := enqueue(c.Backend, alias+" config read", s.ConfigKey, c.Auth, false, false); err != nil {
				return err
			}
		}
	}
	if g := m.Gateway; g != nil && g.ConfigFrom.Type == "etcd" {
		source := g.ConfigFrom
		if err := enqueue(source.Backend, gatewayConfigRead, source.Key, source.Auth, false, false); err != nil {
			return err
		}
	}
	if reg := m.Registry; reg != nil {
		for _, kind := range []string{"http", "grpc"} {
			b := reg.HTTP
			if kind == "grpc" {
				b = reg.GRPC
			}
			if b == nil {
				continue
			}
			key := effectivePrefix(kind, b.Prefix)
			purposes := []string{}
			if kind == "http" && m.Gateway != nil && m.Gateway.Discovery == "registry" {
				purposes = append(purposes, "gateway http discovery")
			}
			for _, alias := range keys(m.Services) {
				s := m.Services[alias]
				if kind == "http" && m.Gateway != nil && m.Gateway.Discovery == "registry" && s.HTTP != nil && s.HTTP.Route != nil || kind == "grpc" && s.GRPC != nil && s.GRPC.Register {
					purposes = append(purposes, alias+" "+kind+" register")
				}
				if kind == "grpc" {
					for _, t := range s.GRPCClients {
						if t.Mode == "discovery" {
							purposes = append(purposes, alias+" grpc discovery")
							break
						}
					}
				}
			}
			if len(purposes) == 0 {
				purposes = append(purposes, "registry."+kind)
			}
			for _, purpose := range purposes {
				write := strings.HasSuffix(purpose, " register")
				auth := b.Auth
				if !write && b.ReadAuth != (Auth{}) {
					auth = b.ReadAuth
				}
				if err := enqueue(b.Backend, purpose, key, auth, true, write); err != nil {
					return err
				}
			}
		}
	}
	results, err := executeBatch(ctx, bindings, reqs)
	if err != nil {
		return err
	}
	for i, res := range results {
		if len(res.Endpoints) == 0 {
			return fmt.Errorf("%s: no verified endpoint", bindings[i].Purpose)
		}
		ids[bindings[i].BackendName] = res.Endpoints[0].ClusterID
	}
	return ValidateKeyUses(keyUses(m, ids))
}

type PoolInstance = wire.PoolInstance

func ReadRegistryPool(ctx context.Context, b EndpointBinding) ([]PoolInstance, error) {
	b.Prefix = true
	b.CheckWrite = false
	response, err := b.execute(ctx, wire.Request{Operation: "pool"})
	return response.Instances, err
}

func ReadRegistryInstances(ctx context.Context, b EndpointBinding, protocol string) ([]PoolInstance, error) {
	if protocol != "http" && protocol != "grpc" {
		return nil, fmt.Errorf("unknown registry protocol %q", protocol)
	}
	b.Prefix = true
	b.CheckWrite = false
	result, err := b.execute(ctx, wire.Request{Operation: "instances", Protocol: protocol})
	return result.Instances, err
}

type RouteTarget = wire.RouteTarget

func ReadRouteTargets(ctx context.Context, b EndpointBinding, discovery string) (map[string]RouteTarget, bool, error) {
	b.Prefix = false
	b.CheckWrite = false
	res, err := b.execute(ctx, wire.Request{Operation: "routes", Discovery: discovery})
	return res.Routes, res.Revision != 0, err
}
