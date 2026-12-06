package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/goairix/cli/internal/scaffold"
	"gopkg.in/yaml.v3"
)

// Store only the verified network, credential references and observed lease, so down can use the applied inputs.
type publication struct {
	Binding            EndpointBinding
	Namespace, Address string
	Instance           PoolInstance
}

func publicationFile(root, alias string) string {
	return filepath.Join(root, ".goairix", "publisher-"+alias+".json")
}

func readPublication(root, alias string) (publication, error) {
	var rec publication
	raw, err := os.ReadFile(publicationFile(root, alias))
	if err != nil {
		return rec, err
	}
	err = json.Unmarshal(raw, &rec)
	return rec, err
}

func writePublication(root, alias string, rec publication) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return saveFile(publicationFile(root, alias), raw)
}

func namespaceIPs(ctx context.Context, id string) (map[string]string, error) {
	raw, err := docker(ctx, "container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", id)
	if err != nil {
		return nil, err
	}
	var networks map[string]struct{ IPAddress, NetworkID string }
	if err = json.Unmarshal([]byte(raw), &networks); err != nil {
		return nil, err
	}
	ips := map[string]string{}
	for k, v := range networks {
		if ip := net.ParseIP(v.IPAddress); ip != nil && !ip.IsUnspecified() {
			ips[k] = ip.String()
			ips[v.NetworkID] = ip.String()
		}
	}
	return ips, nil
}

func probePublisher(ctx context.Context, helper, external, ns, address string) (err error) {
	token := rand.Text()
	id, err := docker(ctx, "run", "--detach", "--rm", "--read-only", "--network", "container:"+ns, helper, "listen", address, token)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, e := docker(cleanup, "rm", "--force", id)
		if e != nil && !strings.Contains(e.Error(), "No such container") {
			err = errors.Join(err, e)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		if _, err = docker(ctx, "run", "--rm", "--read-only", "--network", external, helper, "probe", "http://"+address, token); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("gateway network %s cannot reach candidate %s: %w", external, address, err)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func verifyPublisherDecoder(service string) error {
	root, err := os.OpenRoot(service)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	project, err := scaffold.ReadProject(root)
	if err != nil {
		return err
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	files, err := pack.Render(project)
	if err != nil {
		return err
	}
	fields := []string{"app.go", "gateway.go", "server.go", "loader.go"}
	if project.Has("registry") {
		fields = append(fields, "etcd.go")
	}
	if project.Has("grpc-client") {
		fields = append(fields, "grpc_client.go")
	}
	for _, file := range fields {
		path := "internal/infrastructure/config/" + file
		got, err := regularFile(root, path)
		if err != nil {
			return err
		}
		if !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(files[path].Data)) {
			return fmt.Errorf("%s: cannot verify that registration inputs take priority over the remote configuration", path)
		}
	}
	return nil
}

func pinStackAddress(ctx context.Context, p Plan, s *ServicePlan, network, ns string) (string, error) {
	m := p.Manifest
	edge := m.Network.External
	ips, err := namespaceIPs(ctx, ns)
	if err != nil {
		return "", err
	}
	if ips[edge] == "" || ips[network] == "" {
		return "", fmt.Errorf("%s namespace lacks the required service or gateway network", s.Alias)
	}
	addr := net.JoinHostPort(ips[edge], strconv.Itoa(s.HTTPPort))
	doc, err := decodeDocument(s.Config)
	if err != nil {
		return "", err
	}
	if err = put(doc, "server.http.host", ips[edge]); err != nil {
		return "", err
	}
	s.Environment["SERVER_HTTP_HOST"] = ips[edge]
	s.Environment["SERVER_SERVER_HTTP_HOST"] = ips[edge]
	if s.GRPCEnabled {
		if err = put(doc, "server.grpc.host", ips[network]); err != nil {
			return "", err
		}
		s.Environment["SERVER_GRPC_HOST"] = ips[network]
		s.Environment["SERVER_SERVER_GRPC_HOST"] = ips[network]
	}
	s.Config, err = yaml.Marshal(doc)
	if err != nil {
		return "", err
	}
	return addr, nil
}
func poolBinding(ctx context.Context, root string, m Manifest, s ServicePlan, builder string) (EndpointBinding, error) {
	edge := m.Network.External
	r, err := etcdRuntime(ctx, m, edge, builder, nil)
	if err != nil {
		return EndpointBinding{}, err
	}
	reg := m.Registry.HTTP
	auth := reg.ReadAuth
	if auth == (Auth{}) {
		auth = reg.Auth
	}
	b := EndpointBinding{Root: root, BackendName: reg.Backend, Purpose: "gateway pool", Key: effectivePrefix("http", reg.Prefix) + s.Name + "/", Backend: m.Backends[reg.Backend], Auth: auth, Prefix: true, Runtime: r}
	return b, nil
}

// An interrupted first publication can have a lease but no recorded instance ID.
// Stop the proven local publisher and let its lease withdraw before checking the pool again.
func recoverPendingPublisher(ctx context.Context, root string, p Plan, s ServicePlan, rec publication) error {
	if rec.Namespace == "" || rec.Instance.ID != "" {
		return nil
	}
	r, err := readRuntime(ctx, root, stackProject(p.Manifest))
	if err != nil {
		return err
	}
	if err = r.load(); err != nil {
		return err
	}
	app, err := r.owned(ctx, "container", r.Project+"-"+s.Alias)
	if err != nil {
		return err
	}
	holder, err := r.owned(ctx, "container", r.Project+"-ns-"+s.Alias)
	if err != nil {
		return err
	}
	if app.ID != "" && app.State == "running" {
		mode, err := docker(ctx, "inspect", "--format", "{{.HostConfig.NetworkMode}}", app.ID)
		if err != nil {
			return err
		}
		if holder.ID != rec.Namespace || mode != "container:"+holder.ID {
			return errors.New("pending publisher container or network namespace changed")
		}
		if _, err = docker(ctx, "stop", "--time", "20", app.ID); err != nil {
			return err
		}
	}
	return waitStackWithdrawal(ctx, root, s.Alias)
}

func checkStackPool(ctx context.Context, root string, p Plan, s ServicePlan, builder string) error {
	if !dynamicPublisher(p.Manifest, s) {
		return nil
	}
	if s.Binding.ConfigKey != "" {
		if err := verifyPublisherDecoder(s.Path); err != nil {
			return err
		}
	}
	b, err := poolBinding(ctx, root, p.Manifest, s, builder)
	if err != nil {
		return err
	}
	old, err := readPublication(root, s.Alias)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && old.Instance.ID == "" {
		if err = recoverPendingPublisher(ctx, root, p, s, old); err != nil {
			return err
		}
	}
	pool, err := ReadRegistryPool(ctx, b)
	if err != nil {
		return err
	}
	for _, inst := range pool {
		if old.Binding.Backend.ClusterID == b.Backend.ClusterID && old.Instance == inst {
			continue
		}
		if p.Manifest.Gateway.Pools[s.Name] != "join" {
			return fmt.Errorf("dedicated HTTP pool %s contains another instance (%s)", s.Name, inst.ID)
		}
	}
	return nil
}
func admitStackService(ctx context.Context, root string, p Plan, s *ServicePlan, network, builder, ns string, reused bool) error {
	if !dynamicPublisher(p.Manifest, *s) {
		return nil
	}
	if s.Binding.ConfigKey != "" {
		if err := verifyPublisherDecoder(s.Path); err != nil {
			return err
		}
	}
	m := p.Manifest
	addr, err := pinStackAddress(ctx, p, s, network, ns)
	if err != nil {
		return err
	}
	b, err := poolBinding(ctx, root, m, *s, builder)
	if err != nil {
		return err
	}
	pool, err := ReadRegistryPool(ctx, b)
	if err != nil {
		return err
	}
	old, err := readPublication(root, s.Alias)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	expected := false
	for _, inst := range pool {
		if old.Namespace == ns && old.Instance.ID == inst.ID && old.Instance.Lease == inst.Lease && inst.Address == addr {
			expected = true
			continue
		}
		if m.Gateway.Pools[s.Name] != "join" {
			return fmt.Errorf("dedicated HTTP pool %s contains another instance (%s); registration stopped", s.Name, inst.ID)
		}
		if inst.Address == addr {
			return fmt.Errorf("gateway pool %s already uses %s", s.Name, addr)
		}
	}
	if reused && expected {
		return nil
	}
	if reused {
		return fmt.Errorf("running publisher %s has no verified instance in its configured pool", s.Alias)
	}
	if err = probePublisher(ctx, b.Runtime.HelperImage, m.Network.External, ns, addr); err != nil {
		return err
	}
	return writePublication(root, s.Alias, publication{Binding: b, Namespace: ns, Address: addr})
}

func waitStackPublisher(ctx context.Context, root string, p Plan, s ServicePlan, network, builder, ns string) error {
	if !dynamicPublisher(p.Manifest, s) {
		return nil
	}
	rec, err := readPublication(root, s.Alias)
	if err != nil {
		return err
	}
	if rec.Namespace != ns {
		return errors.New("publisher namespace changed since admission")
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for {
		instances, err := ReadRegistryPool(ctx, rec.Binding)
		if err != nil {
			return err
		}
		for _, inst := range instances {
			if inst.Address == rec.Address {
				rec.Instance = inst
				return writePublication(root, s.Alias, rec)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("HTTP registration for %s at %s: %w", s.Name, rec.Address, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func waitStackWithdrawal(ctx context.Context, root, alias string) error {
	rec, err := readPublication(root, alias)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for {
		active, err := ReadRegistryPool(ctx, rec.Binding)
		if err != nil {
			return err
		}
		found := false
		for _, inst := range active {
			if inst.Address == rec.Address && (rec.Instance.ID == "" || inst.ID == rec.Instance.ID && inst.Lease == rec.Instance.Lease) {
				found = true
				break
			}
		}
		if !found {
			return os.Remove(publicationFile(root, alias))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for withdrawal of %s: %w", alias, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}
