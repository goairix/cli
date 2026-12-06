package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type serviceObservation struct {
	Alias                                              string
	HTTP, GRPC                                         int
	HTTPHost, GRPCHost                                 string
	HTTPRegistry, GRPCRegistry, Outbound, RemoteConfig bool
}

func observations(p Plan) []serviceObservation {
	out := make([]serviceObservation, 0, len(p.Services))
	for _, s := range p.Services {
		o := serviceObservation{Alias: s.Alias, RemoteConfig: s.Binding.ConfigKey != "", HTTPRegistry: s.Binding.HTTP != nil && s.Binding.HTTP.Route != nil && p.Manifest.Gateway != nil && p.Manifest.Gateway.Discovery == "registry", GRPCRegistry: s.Binding.GRPC != nil && s.Binding.GRPC.Register}
		for _, target := range s.Binding.GRPCClients {
			if target.Mode == "discovery" {
				o.Outbound = true
			}
		}
		var config struct {
			Server struct{ HTTP, GRPC struct{ Host string } }
		}
		_ = yaml.Unmarshal(s.Config, &config)
		o.HTTPHost, o.GRPCHost = config.Server.HTTP.Host, config.Server.GRPC.Host
		if s.HTTPEnabled {
			o.HTTP = s.HTTPPort
		}
		if s.GRPCEnabled {
			o.GRPC = s.GRPCPort
		}
		out = append(out, o)
	}
	return out
}

func checkListen(ctx context.Context, builder, id, host string, port int) error {
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip == nil && host != "localhost" {
		return fmt.Errorf("listener host %q is not a local address", host)
	}
	_, err := docker(ctx, "run", "--rm", "--read-only", "--network", "container:"+id, builder, "timeout", "2", "bash", "-c", `exec 3<>"/dev/tcp/$1/$2"`, "bash", host, strconv.Itoa(port))
	return err
}

func waitListening(ctx context.Context, builder, id string, o serviceObservation) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for _, p := range []struct {
		host string
		port int
	}{{o.HTTPHost, o.HTTP}, {o.GRPCHost, o.GRPC}} {
		if p.port == 0 {
			continue
		}
		for {
			if err := checkListen(ctx, builder, id, p.host, p.port); err == nil {
				break
			}
			a, err := inspectResource(ctx, "container", id)
			if err != nil {
				return err
			}
			if a.State != "running" {
				return fmt.Errorf("service %s container %s is %s; inspect docker logs", o.Alias, id, a.State)
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("service %s TCP port %d: %w", o.Alias, p.port, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	return nil
}

func Status(ctx context.Context, root string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	real, err := checkStackDirectory(root)
	if err != nil {
		return "", err
	}
	project, err := runtimeProject(real)
	if err != nil {
		return "", err
	}
	r, err := readRuntime(ctx, real, project)
	if err != nil {
		return "", err
	}
	if err = r.load(); err != nil {
		return "", err
	}
	if err = r.checkProject(ctx); err != nil {
		return "", err
	}
	var out strings.Builder
	stage := r.Stage
	if stage == "" {
		stage = "not applied"
	}
	fmt.Fprintf(&out, "Project %s: %s\n", r.Project, stage)
	var l imageLock
	if b, e := os.ReadFile(filepath.Join(real, "goairix.stack.lock")); e == nil {
		_ = yaml.Unmarshal(b, &l)
	}
	evidence := func(enabled bool) string {
		if enabled {
			return "unverified"
		}
		return "disabled"
	}
	for _, name := range keys(r.Resources) {
		rec := r.Resources[name][0]
		a, e := r.owned(ctx, rec.Kind, name)
		if e != nil {
			return out.String(), e
		}
		state := a.State
		if a.ID == "" {
			state = "absent"
		} else if rec.Kind == "network" {
			state = "present"
		}
		fmt.Fprintf(&out, "%s %s: %s (%s)\n", rec.Kind, name, state, a.ID)
		if rec.Kind != "container" {
			continue
		}
		for _, s := range r.Services {
			if s.Alias != rec.Service {
				continue
			}
			for _, p := range []struct {
				name, host string
				port       int
			}{{"HTTP", s.HTTPHost, s.HTTP}, {"gRPC", s.GRPCHost, s.GRPC}} {
				state := "disabled"
				if p.port > 0 {
					state = "unverified"
					if a.State == "running" && l.Builder != "" {
						if err := checkListen(ctx, l.Builder, a.ID, p.host, p.port); err == nil {
							state = "listening"
						} else {
							state = "TCP probe failed"
						}
					}
				}
				fmt.Fprintf(&out, "  %s: %s\n", p.name, state)
			}
			registered := func(proto string, enabled bool) string {
				if !enabled {
					return "disabled"
				}
				if a.State != "running" {
					return "unverified (container not running)"
				}
				rows, err := r.registered(ctx, r.ObservedManifest, s, a.ID, proto)
				if err != nil {
					return "unverified (" + err.Error() + ")"
				}
				if len(rows) == 0 {
					return "absent (registry read)"
				}
				var parts []string
				for _, row := range rows {
					parts = append(parts, fmt.Sprintf("%s %s lease %x", row.Instance.Service, row.Instance.Address, row.Instance.Lease))
				}
				return "registered (" + strings.Join(parts, ", ") + ")"
			}
			discovery := "disabled"
			if s.Outbound {
				discovery = "configured (client connection unverified)"
			}
			fmt.Fprintf(&out, "  HTTP registration: %s\n  gRPC registration: %s\n  outbound gRPC discovery: %s\n  remote config adopted: %s\n  message consumer: unverified\n", registered("http", s.HTTPRegistry), registered("grpc", s.GRPCRegistry), discovery, evidence(s.RemoteConfig))
		}
	}
	for _, alias := range keys(r.Managed) {
		b, err := os.ReadFile(filepath.Join(r.history, "cluster-"+alias+".json"))
		if err != nil {
			return out.String(), err
		}
		var c clusterRecord
		if err = json.Unmarshal(b, &c); err != nil {
			return out.String(), err
		}
		if c.Phase != "established" {
			continue
		}
		ready, err := c.verifyMembers(ctx)
		if ready {
			fmt.Fprintf(&out, "etcd %s: quorum and leader verified (cluster %s, %d/%d endpoints", alias, c.ClusterID, len(c.online), len(c.Volumes))
			if len(c.online) < len(c.Volumes) {
				out.WriteString(", degraded")
			}
			out.WriteString(")\n")
			for _, member := range keys(c.Volumes) {
				state := "offline"
				if slices.Contains(c.online, member) {
					state = "verified member " + c.Members[member]
				}
				fmt.Fprintf(&out, "  %s: %s\n", memberURL(member, 2379), state)
			}
		} else {
			fmt.Fprintf(&out, "etcd %s: unavailable (%v)\n", alias, err)
		}
	}
	if r.Observer.HelperImage != "" {
		for _, name := range keys(r.ObservedManifest.Backends) {
			b := r.ObservedManifest.Backends[name]
			if b.Mode != "external" {
				continue
			}
			binding, ok := observedEndpointKey(r.ObservedManifest, name)
			for _, ep := range b.Endpoints {
				result := "unverified (no read scope)"
				if ok {
					b.Endpoints = []string{ep}
					binding.Root = real
					binding.Runtime = r.Observer
					binding.Backend = b
					binding.BackendName = name
					response, e := VerifyEndpoints(ctx, binding)
					if e != nil {
						result = e.Error()
					} else if len(response) > 0 {
						result = "verified cluster " + response[0].ClusterID
					}
				}
				fmt.Fprintf(&out, "etcd %s endpoint %s: %s\n", name, ep, result)
			}
		}
	}
	out.WriteString(reportGatewayProbes(ctx, r.AppliedManifest))
	return out.String(), nil
}

type registrationEvidence struct {
	Protocol string
	Binding  EndpointBinding
	Instance PoolInstance
}

func (r *runtimeState) registered(ctx context.Context, m Manifest, s serviceObservation, actualID string, protocol string) ([]registrationEvidence, error) {
	if r.Observer.HelperImage == "" || m.Registry == nil {
		return nil, errors.New("registration reader unavailable")
	}
	rb := m.Registry.HTTP
	port := s.HTTP
	if protocol == "grpc" {
		rb = m.Registry.GRPC
		port = s.GRPC
	}
	if rb == nil {
		return nil, errors.New("registry binding unavailable")
	}
	ref, err := r.Observer.backend(m, rb.Backend)
	if err != nil {
		return nil, err
	}
	purpose := s.Alias + " " + protocol + " register"
	netName := r.Observer.Network
	if override := r.Observer.Networks[purpose]; override != "" {
		netName = override
	}
	ns := actualID
	if holder := r.Resources[r.Project+"-ns-"+s.Alias]; len(holder) > 0 {
		a, err := r.owned(ctx, "container", r.Project+"-ns-"+s.Alias)
		if err != nil {
			return nil, err
		}
		ns = a.ID
	}
	ips, err := namespaceIPs(ctx, ns)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(ips[netName], strconv.Itoa(port))
	a := rb.ReadAuth
	if a == (Auth{}) {
		a = rb.Auth
	}
	b := EndpointBinding{Root: r.root, BackendName: rb.Backend, Backend: ref, Auth: a, Purpose: purpose, Key: effectivePrefix(protocol, rb.Prefix), Prefix: true, Runtime: r.Observer}
	rows, err := ReadRegistryInstances(ctx, b, protocol)
	if err != nil {
		return nil, err
	}
	var matched []registrationEvidence
	for _, row := range rows {
		if row.Address == addr {
			matched = append(matched, registrationEvidence{protocol, b, row})
		}
	}
	return matched, nil
}

func (r *runtimeState) captureRegistrations(ctx context.Context, m Manifest, s serviceObservation, id string) error {
	if !s.HTTPRegistry && !s.GRPCRegistry {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for _, proto := range []string{"http", "grpc"} {
		if proto == "http" && !s.HTTPRegistry || proto == "grpc" && !s.GRPCRegistry {
			continue
		}
		for {
			records, err := r.registered(ctx, m, s, id, proto)
			if err != nil {
				return err
			}
			if len(records) > 0 {
				if r.Leases == nil {
					r.Leases = map[string][]registrationEvidence{}
				}
				keep := []registrationEvidence{}
				for _, v := range r.Leases[s.Alias] {
					if v.Protocol != proto {
						keep = append(keep, v)
					}
				}
				r.Leases[s.Alias] = append(keep, records...)
				if err := r.save("verified " + s.Alias + " " + proto + " registration"); err != nil {
					return err
				}
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s %s registration: %w", s.Alias, proto, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	return nil
}
func (r *runtimeState) withdraw(ctx context.Context, alias string) error {
	if err := waitStackWithdrawal(ctx, r.root, alias); err != nil {
		return err
	}
	rows := r.Leases[alias]
	if len(rows) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	for _, row := range rows {
		for {
			values, err := ReadRegistryInstances(ctx, row.Binding, row.Protocol)
			if err != nil {
				return err
			}
			active := false
			for _, v := range values {
				if row.Instance.ID == v.ID && row.Instance.Key == v.Key && row.Instance.Lease == v.Lease {
					active = true
					break
				}
			}
			if !active {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s %s lease withdrawal: %w", alias, row.Protocol, ctx.Err())
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	delete(r.Leases, alias)
	return r.save("withdrawn " + alias)
}

func observedEndpointKey(m Manifest, alias string) (EndpointBinding, bool) {
	if c := m.ConfigCenter; c != nil && c.Backend == alias {
		for _, n := range keys(m.Services) {
			if key := m.Services[n].ConfigKey; key != "" {
				return EndpointBinding{Key: key, Auth: c.Auth, Purpose: n + " config read"}, true
			}
		}
	}
	if g := m.Gateway; g != nil && g.RoutesFrom.Backend == alias {
		return EndpointBinding{Key: g.RoutesFrom.Key, Auth: g.RoutesFrom.Auth, Purpose: "gateway route read"}, true
	}
	if r := m.Registry; r != nil {
		for _, proto := range []string{"http", "grpc"} {
			ref := r.HTTP
			if proto == "grpc" {
				ref = r.GRPC
			}
			if ref == nil || ref.Backend != alias {
				continue
			}
			a := ref.ReadAuth
			if a == (Auth{}) {
				a = ref.Auth
			}
			purpose := "registry." + proto
			if proto == "http" && m.Gateway != nil && m.Gateway.Discovery == "registry" {
				purpose = "gateway http discovery"
			}
			return EndpointBinding{Key: effectivePrefix(proto, ref.Prefix), Prefix: true, Auth: a, Purpose: purpose}, true
		}
	}
	return EndpointBinding{}, false
}
