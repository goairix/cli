package stack

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type clusterRecord struct {
	ManagerInitialized                                     bool `json:",omitempty"`
	online                                                 []string
	Owner, Daemon, Project, Alias, Phase, Token, ClusterID string
	Volumes, Members                                       map[string]string
}

func (c *clusterRecord) check(owner, daemon, project, alias string, members int) error {
	if c.Owner != owner || c.Daemon != daemon || c.Project != project || c.Alias != alias || members != len(c.Volumes) {
		return fmt.Errorf("managed cluster %s conflicts with recorded owner or member count; restore its original record and volumes", alias)
	}
	return nil
}
func (c *clusterRecord) save(dir string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return saveFile(filepath.Join(dir, "cluster-"+c.Alias+".json"), b)
}
func (c *clusterRecord) volume(member string) string { return c.Project + "-" + member + "-data" }
func memberURL(member string, port int) string       { return "http://" + member + ":" + strconv.Itoa(port) }

func (r *runtimeState) planClusters(ctx context.Context, m Manifest, bootstrap bool) (map[string]*clusterRecord, error) {
	out := map[string]*clusterRecord{}
	for _, alias := range keys(m.Backends) {
		b := m.Backends[alias]
		if b.Mode != "managed" {
			continue
		}
		var c clusterRecord
		data, err := os.ReadFile(filepath.Join(r.history, "cluster-"+alias+".json"))
		switch {
		case err == nil:
			if err = json.Unmarshal(data, &c); err != nil {
				return nil, err
			}
			if err = c.check(r.Owner, r.Daemon, r.Project, alias, b.Members); err != nil {
				return nil, err
			}
			if c.Phase != "allocating" && c.Phase != "bootstrapping" && c.Phase != "established" {
				return nil, fmt.Errorf("invalid cluster %s record phase", alias)
			}
		case errors.Is(err, os.ErrNotExist):
			if old := r.Managed[alias]; old.ClusterID != "" {
				return nil, fmt.Errorf("managed cluster %s record missing; restore historical record for %s", alias, old.ClusterID)
			}
			// Look for all historical members, including a previous different topology.
			for i := 1; i <= 3; i++ {
				vol := fmt.Sprintf("%s-etcd-%s-%d-data", r.Project, alias, i)
				a, err := inspectResource(ctx, "volume", vol)
				if err != nil {
					return nil, err
				}
				if a.ID != "" {
					return nil, fmt.Errorf("volume %s exists but cluster record is absent; restore record", vol)
				}
			}
			if !bootstrap {
				return nil, fmt.Errorf("first allocation for %s requires up --bootstrap", alias)
			}
			c = r.newCluster(alias, b.Members)
		default:
			return nil, err
		}
		out[alias] = &c
	}
	return out, nil
}
func (r *runtimeState) newCluster(alias string, members int) clusterRecord {
	c := clusterRecord{
		Owner:   r.Owner,
		Daemon:  r.Daemon,
		Project: r.Project,
		Alias:   alias,
		Phase:   "allocating",
		Token:   rand.Text(),
		Volumes: map[string]string{},
		Members: map[string]string{},
	}
	for i := 1; i <= members; i++ {
		c.Volumes[fmt.Sprintf("etcd-%s-%d", alias, i)] = rand.Text()
	}
	return c
}

func (c *clusterRecord) compose(doc *composeFile, image string) {
	peers := []string{}
	for _, m := range keys(c.Volumes) {
		peers = append(peers, m+"="+memberURL(m, 2380))
	}
	for _, m := range keys(c.Volumes) {
		vol := c.volume(m)
		doc.Volumes[vol] = map[string]any{"name": vol, "external": true}
		doc.Services[m] = map[string]any{"image": image, "entrypoint": []string{"/usr/local/bin/etcd"}, "command": []string{
			"--name", m, "--data-dir", "/data/etcd", "--listen-client-urls", "http://0.0.0.0:2379", "--advertise-client-urls", memberURL(m, 2379),
			"--listen-peer-urls", "http://0.0.0.0:2380", "--initial-advertise-peer-urls", memberURL(m, 2380),
			"--initial-cluster", strings.Join(peers, ","), "--initial-cluster-token", c.Token, "--initial-cluster-state", "new",
		}, "volumes": []string{vol + ":/data"}}
	}
}

const volumeIDLabel = "io.goairix.stack.volume"

func (r *runtimeState) allocateClusters(ctx context.Context, l imageLock, clusters map[string]*clusterRecord) error {
	// Inspect every volume before allowing any allocation or marker write.
	for _, alias := range keys(clusters) {
		c := clusters[alias]
		for _, member := range keys(c.Volumes) {
			name := c.volume(member)
			a, err := inspectResource(ctx, "volume", name)
			if err != nil {
				return err
			}
			if a.ID == "" {
				if c.Phase != "allocating" {
					return fmt.Errorf("original volume %s is missing; restore it, or use stack up --bootstrap if all stack containers and managed volumes were cleared", name)
				}
			} else {
				if a.Labels[ownerLabel] != c.Owner || a.Labels[volumeIDLabel] != c.Volumes[member] {
					return fmt.Errorf("volume %s identity differs from cluster record", name)
				}
				if err := c.inspectMarker(ctx, l.Builder, member); err != nil {
					return err
				}
			}
		}
	}
	for _, alias := range keys(clusters) {
		c := clusters[alias]
		if c.Phase != "allocating" {
			continue
		}
		if err := c.save(r.history); err != nil {
			return err
		}
		for _, member := range keys(c.Volumes) {
			name := c.volume(member)
			a, err := inspectResource(ctx, "volume", name)
			if err != nil {
				return err
			}
			if a.ID == "" {
				if _, err = docker(ctx, "volume", "create", "--label", ownerLabel+"="+r.Owner, "--label", volumeIDLabel+"="+c.Volumes[member], name); err != nil {
					return err
				}
			}
			a, err = inspectResource(ctx, "volume", name)
			if err != nil {
				return err
			}
			if a.Labels[ownerLabel] != r.Owner || a.Labels[volumeIDLabel] != c.Volumes[member] {
				return fmt.Errorf("cannot identify allocated volume %s", name)
			}
			_, err = docker(ctx, "run", "--rm", "--network", "none", "--mount", "type=volume,src="+name+",dst=/data", l.Builder, "sh", "-ec",
				`if test -e /data/.goairix-volume; then test "$(cat /data/.goairix-volume)" = "$1"; else test -z "$(ls -A /data)" && printf '%s\n' "$1" >/data/.goairix-volume && sync; fi`, "sh", c.Volumes[member])
			if err != nil {
				return fmt.Errorf("allocate volume %s: %w", name, err)
			}
		}
		c.Phase = "bootstrapping"
		if err := c.save(r.history); err != nil {
			return err
		}
	}
	return nil
}

func (c *clusterRecord) inspectMarker(ctx context.Context, builder, member string) error {
	name := c.volume(member)
	script := `test "$(cat /data/.goairix-volume)" = "$1"`
	if c.Phase == "allocating" {
		script = `if test -e /data/.goairix-volume; then test "$(cat /data/.goairix-volume)" = "$1"; else test -z "$(ls -A /data)"; fi`
	}
	if c.Phase == "established" {
		script += ` && test -s /data/etcd/member/snap/db && test -d /data/etcd/member/wal`
	}
	_, err := docker(ctx, "run", "--rm", "--network", "none", "--read-only", "--mount", "type=volume,src="+name+",dst=/data,readonly", builder, "sh", "-ec", script, "sh", c.Volumes[member])
	if err != nil {
		return fmt.Errorf("volume %s has a missing or wrong marker or original etcd data: %w", name, err)
	}
	return nil
}

type etcdHeader struct {
	Cluster uint64 `json:"cluster_id"`
	Member  uint64 `json:"member_id"`
}

func (c *clusterRecord) verifyMembers(ctx context.Context, containers map[string]string) (bool, error) {
	online := map[string]string{}
	cluster := c.ClusterID
	var last error
	for _, member := range keys(c.Volumes) {
		containerID := containers[member]
		if containerID == "" {
			continue
		}
		args := []string{"exec", containerID, "etcdctl", "--endpoints=http://127.0.0.1:2379", "--dial-timeout=1s", "--command-timeout=2s", "-w", "json"}
		raw, err := docker(ctx, append(args, "endpoint", "status")...)
		if err != nil {
			last = err
			continue
		}
		var status []struct {
			Status struct {
				Header etcdHeader
				Leader uint64
			}
		}
		if err = json.Unmarshal([]byte(raw), &status); err != nil {
			return false, err
		}
		if len(status) != 1 || status[0].Status.Header.Cluster == 0 || status[0].Status.Header.Member == 0 {
			return false, errors.New("invalid etcd endpoint response")
		}
		h := status[0].Status.Header
		id, mid := strconv.FormatUint(h.Cluster, 16), strconv.FormatUint(h.Member, 16)
		if cluster == "" {
			cluster = id
		}
		if cluster != id || (c.Phase == "established" && c.Members[member] != mid) {
			return false, fmt.Errorf("etcd %s cluster/member identity mismatch: cluster %s member %s", member, id, mid)
		}
		if status[0].Status.Leader == 0 {
			continue
		}
		raw, err = docker(ctx, append(args, "member", "list")...)
		if err != nil {
			last = err
			continue
		}
		var list struct {
			Header  etcdHeader
			Members []struct {
				ID       uint64
				Name     string
				PeerURLs []string
			}
		}
		if err = json.Unmarshal([]byte(raw), &list); err != nil {
			return false, err
		}
		if list.Header.Cluster != h.Cluster || len(list.Members) != len(c.Volumes) {
			return false, errors.New("etcd member roster differs from cluster record")
		}
		ready := true
		for _, m := range list.Members {
			if m.Name == "" {
				ready = false
				continue
			}
			if c.Volumes[m.Name] == "" || len(m.PeerURLs) != 1 || m.PeerURLs[0] != memberURL(m.Name, 2380) || (c.Phase == "established" && c.Members[m.Name] != strconv.FormatUint(m.ID, 16)) {
				return false, fmt.Errorf("etcd member %s differs from cluster record", m.Name)
			}
		}
		if ready {
			online[member] = mid
		}
	}
	need := len(c.Volumes)
	if c.Phase == "established" {
		need = need/2 + 1
	}
	if len(online) < need {
		waiting := fmt.Errorf("cluster %s waiting for %d members with leader, observed %d", c.Alias, need, len(online))
		return false, errors.Join(waiting, last)
	}
	c.online = keys(online)
	if c.Phase != "established" {
		c.ClusterID = cluster
		c.Members = online
		c.Phase = "established"
	}
	return true, nil
}

func (r *runtimeState) verifyClusters(ctx context.Context, m Manifest, clusters map[string]*clusterRecord) (map[string]Backend, error) {
	out := map[string]Backend{}
	for _, alias := range keys(clusters) {
		r.progress.report("Waiting for etcd cluster %s to be ready…", "正在等待 etcd 集群 %s 就绪…", alias)
		c := clusters[alias]
		// start captured each member's verified container ID before cluster admission.
		containers := make(map[string]string, len(c.Volumes))
		for member := range c.Volumes {
			containers[member] = r.Resources[r.Project+"-"+member][0].ID
		}
		stage, cancel := context.WithTimeout(ctx, time.Minute)
		for {
			ready, err := c.verifyMembers(stage, containers)
			if ready {
				break
			}
			if err != nil && !strings.Contains(err.Error(), "waiting for") {
				cancel()
				return nil, err
			}
			select {
			case <-stage.Done():
				cancel()
				return nil, fmt.Errorf("cluster %s readiness: %w", alias, err)
			case <-time.After(400 * time.Millisecond):
			}
		}
		cancel()
		if err := c.save(r.history); err != nil {
			return nil, err
		}
		b := m.Backends[alias]
		b.ClusterID = c.ClusterID
		for _, member := range c.online {
			b.Endpoints = append(b.Endpoints, memberURL(member, 2379))
		}
		out[alias] = b
	}
	return out, nil
}

// CheckRuntimePlan uses the last daemon identity without connecting to Docker.
func CheckRuntimePlan(root string, m Manifest) error {
	b, err := os.ReadFile(filepath.Join(root, ".goairix", "daemon"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	root, err = canonicalPath(root)
	if err != nil {
		return err
	}
	for _, alias := range keys(m.Backends) {
		backend := m.Backends[alias]
		if backend.Mode != "managed" {
			continue
		}
		file := filepath.Join(base, "goairix", "stacks", digest(b), stackProject(m), "cluster-"+alias+".json")
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var c clusterRecord
		if err = json.Unmarshal(data, &c); err != nil {
			return err
		}
		if err = c.check(digest([]byte(root)), string(b), stackProject(m), alias, backend.Members); err != nil {
			return err
		}
	}
	return nil
}
