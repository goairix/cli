package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

const portsFile = "ports.json"

const (
	basePortEtcd       = 2379
	basePortEtcdUI     = 18090
	basePortPostgres   = 5432
	basePortMySQL      = 3306
	basePortRedis      = 6379
	basePortRabbitMQ   = 5672
	basePortRabbitMQUI = 15672
	basePortMinIO      = 9000
	basePortMinIOUI    = 9001
	basePortHTTP       = 18081
	basePortGRPC       = 13001
	basePortWS         = 14001
	basePortHealth     = 15001
)

// PortRegistry stores stable auto-allocated local ports in .goairix/ports.json.
type PortRegistry struct {
	Ports map[string]int `json:"ports"`
}

func loadPortRegistry(root string) (*PortRegistry, error) {
	reg := &PortRegistry{Ports: map[string]int{}}
	path := filepath.Join(root, ".goairix", portsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, reg); err != nil {
		return nil, err
	}
	if reg.Ports == nil {
		reg.Ports = map[string]int{}
	}
	return reg, nil
}

func (r *PortRegistry) save(root string) error {
	dir := filepath.Join(root, ".goairix")
	if err := privateDir(dir); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, portsFile), append(b, '\n'), 0600)
}

// AllocatedPorts holds the resolved host loopback ports for a workspace run.
type AllocatedPorts struct {
	Etcd       int
	EtcdUI     int
	Postgres   int
	MySQL      int
	Redis      int
	RabbitMQ   int
	RabbitMQUI int
	MinIO      int
	MinIOUI    int
	Services   map[string]ServicePorts
}

// ResolvePorts assigns deterministic, non-colliding loopback ports for the workspace.
// Explicit ports in goairix.stack.yaml always win; omitted ports reuse .goairix/ports.json or pick free ports.
func ResolvePorts(root string, m Manifest, services []ServicePlan, persist bool) (AllocatedPorts, error) {
	reg, err := loadPortRegistry(root)
	if err != nil {
		return AllocatedPorts{}, err
	}
	used := map[int]bool{}
	if m.GatewayEnabled() {
		_, portStr, err := net.SplitHostPort(m.Gateway.EffectiveListen())
		if err == nil {
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				used[p] = true
			}
		}
	}
	// Reserve all explicit ports from the manifest first so auto-allocation never collides with them.
	if m.EtcdEnabled() {
		if m.Infra.Etcd.Port > 0 {
			used[m.Infra.Etcd.Port] = true
		}
		if m.EtcdUIEnabled() && m.Infra.Etcd.UIPort > 0 {
			used[m.Infra.Etcd.UIPort] = true
		}
	}
	if m.PostgresLocal() && m.Infra.Postgres.Port > 0 {
		used[m.Infra.Postgres.Port] = true
	}
	if m.MySQLLocal() && m.Infra.MySQL.Port > 0 {
		used[m.Infra.MySQL.Port] = true
	}
	if m.RedisLocal() && m.Infra.Redis.Port > 0 {
		used[m.Infra.Redis.Port] = true
	}
	if m.RabbitMQLocal() {
		if m.Infra.RabbitMQ.Port > 0 {
			used[m.Infra.RabbitMQ.Port] = true
		}
		if m.Infra.RabbitMQ.UIPort > 0 {
			used[m.Infra.RabbitMQ.UIPort] = true
		}
	}
	if m.MinIOLocal() {
		if m.Infra.MinIO.Port > 0 {
			used[m.Infra.MinIO.Port] = true
		}
		if m.Infra.MinIO.UIPort > 0 {
			used[m.Infra.MinIO.UIPort] = true
		}
	}
	for _, s := range services {
		if p := s.Binding.Ports; p != nil {
			for _, port := range []int{p.HTTP, p.GRPC, p.WS, p.Health} {
				if port > 0 {
					used[port] = true
				}
			}
		}
	}

	alloc := func(slot string, explicit, base int) (int, error) {
		if explicit > 0 {
			reg.Ports[slot] = explicit
			return explicit, nil
		}
		if prev := reg.Ports[slot]; prev > 0 && !used[prev] {
			used[prev] = true
			return prev, nil
		}
		for port := base; port <= 65535; port++ {
			if used[port] {
				continue
			}
			if portAvailable(port) {
				used[port] = true
				reg.Ports[slot] = port
				return port, nil
			}
		}
		return 0, fmt.Errorf("no free local port available for %s starting at %d", slot, base)
	}

	out := AllocatedPorts{Services: map[string]ServicePorts{}}
	if m.EtcdEnabled() {
		out.Etcd, err = alloc("infra.etcd", m.Infra.Etcd.Port, basePortEtcd)
		if err != nil {
			return out, err
		}
		if m.EtcdUIEnabled() {
			out.EtcdUI, err = alloc("infra.etcd.ui", m.Infra.Etcd.UIPort, basePortEtcdUI)
			if err != nil {
				return out, err
			}
		}
	}
	resolveExternalOrLocal := func(slot string, external bool, explicit, base int) (int, error) {
		if external {
			if explicit > 0 {
				return explicit, nil
			}
			return base, nil
		}
		return alloc(slot, explicit, base)
	}
	if m.PostgresEnabled() {
		if out.Postgres, err = resolveExternalOrLocal("infra.postgres", m.Infra.Postgres.External, m.Infra.Postgres.Port, basePortPostgres); err != nil {
			return out, err
		}
	}
	if m.MySQLEnabled() {
		if out.MySQL, err = resolveExternalOrLocal("infra.mysql", m.Infra.MySQL.External, m.Infra.MySQL.Port, basePortMySQL); err != nil {
			return out, err
		}
	}
	if m.RedisEnabled() {
		if out.Redis, err = resolveExternalOrLocal("infra.redis", m.Infra.Redis.External, m.Infra.Redis.Port, basePortRedis); err != nil {
			return out, err
		}
	}
	if m.RabbitMQEnabled() {
		if out.RabbitMQ, err = resolveExternalOrLocal("infra.rabbitmq", m.Infra.RabbitMQ.External, m.Infra.RabbitMQ.Port, basePortRabbitMQ); err != nil {
			return out, err
		}
		if out.RabbitMQUI, err = resolveExternalOrLocal("infra.rabbitmq.ui", m.Infra.RabbitMQ.External, m.Infra.RabbitMQ.UIPort, basePortRabbitMQUI); err != nil {
			return out, err
		}
	}
	if m.MinIOEnabled() {
		if out.MinIO, err = resolveExternalOrLocal("infra.minio", m.Infra.MinIO.External, m.Infra.MinIO.Port, basePortMinIO); err != nil {
			return out, err
		}
		if out.MinIOUI, err = resolveExternalOrLocal("infra.minio.ui", m.Infra.MinIO.External, m.Infra.MinIO.UIPort, basePortMinIOUI); err != nil {
			return out, err
		}
	}
	for _, s := range services {
		var sp ServicePorts
		var explicit ServicePorts
		if s.Binding.Ports != nil {
			explicit = *s.Binding.Ports
		}
		if s.HTTPEnabled {
			if sp.HTTP, err = alloc("svc."+s.Alias+".http", explicit.HTTP, basePortHTTP); err != nil {
				return out, err
			}
		}
		if s.GRPCEnabled {
			if sp.GRPC, err = alloc("svc."+s.Alias+".grpc", explicit.GRPC, basePortGRPC); err != nil {
				return out, err
			}
		}
		if s.WSEnabled {
			if sp.WS, err = alloc("svc."+s.Alias+".ws", explicit.WS, basePortWS); err != nil {
				return out, err
			}
		}
		if s.HealthEnabled {
			if sp.Health, err = alloc("svc."+s.Alias+".health", explicit.Health, basePortHealth); err != nil {
				return out, err
			}
		}
		out.Services[s.Alias] = sp
	}
	if persist {
		if err := reg.save(root); err != nil {
			return out, err
		}
	}
	return out, nil
}

func portAvailable(port int) bool {
	// Check both loopback and wildcard tcp4: on macOS, binding 127.0.0.1:P can succeed
	// while another process is already bound to 0.0.0.0:P (e.g. health listeners).
	ln1, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln1.Close()
	ln2, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	_ = ln2.Close()
	return true
}
