package stack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

type configReceipt struct {
	Schema           int    `json:"schema"`
	PID              int    `json:"pid"`
	Source           string `json:"source"`
	Key              string `json:"key"`
	ClusterID        string `json:"cluster_id"`
	ObservedRevision int64  `json:"observed_revision"`
	AppliedRevision  int64  `json:"applied_revision"`
	State            string `json:"state"`
}

func readConfigReceipt(dir string, started time.Time) (configReceipt, bool) {
	receipt := configReceipt{ObservedRevision: -1, AppliedRevision: -1}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return receipt, false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return receipt, false
	}
	defer func() { _ = root.Close() }()
	info, err = root.Lstat("config.json")
	if err != nil || !info.Mode().IsRegular() {
		return receipt, false
	}
	// A receipt can be replaced while status runs. Never block on a swapped FIFO.
	f, err := root.OpenFile("config.json", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return receipt, false
	}
	defer func() { _ = f.Close() }()
	const limit = 8 << 10
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || current.Size() > limit || current.ModTime().Before(started) {
		return receipt, false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &receipt) != nil {
		return receipt, false
	}
	return receipt, true
}

func (r *runtimeState) configReader(m Manifest, alias string, gateway bool, source map[string]string) (EndpointBinding, bool) {
	var key, backend, purpose string
	var auth Auth
	if gateway {
		if m.Gateway == nil || m.Gateway.Mode != "managed" || m.Gateway.ConfigFrom.Type != "etcd" {
			return EndpointBinding{}, false
		}
		c := m.Gateway.ConfigFrom
		key, backend, purpose, auth = c.Key, c.Backend, gatewayConfigRead, c.Auth
	} else if c := m.ConfigCenter; c != nil {
		key, backend, purpose, auth = m.Services[alias].ConfigKey, c.Backend, alias+" config read", c.Auth
	}
	if key == "" || key != source["CONFIG_CENTER_ETCD_KEY"] || strings.Join(backendURLs(m, backend), ",") != source["CONFIG_CENTER_ETCD_ENDPOINTS"] {
		return EndpointBinding{}, false
	}
	b, err := r.Observer.backend(m, backend)
	return EndpointBinding{Root: r.root, BackendName: backend, Backend: b, Purpose: purpose, Key: key, Auth: auth, Runtime: r.Observer}, err == nil
}

func (r *runtimeState) configStatus(ctx context.Context, id, alias string, source map[string]string, gateway bool, lang locale.Language) string {
	report := formatContainerSources(source, gateway, lang)
	dir := filepath.Join(r.dir, "status-"+alias)
	if source["CONFIG_CENTER_TYPE"] != "etcd" || source["GOAIRIX_CONFIG_STATUS_FILE"] != configStatusFile || source["status-mount"] != dir {
		return report
	}
	started, err := time.Parse(time.RFC3339Nano, source["started"])
	if err != nil {
		return report
	}
	receipt, ok := readConfigReceipt(dir, started)
	if !ok {
		return report
	}
	reader, ok := r.configReader(r.ObservedManifest, alias, gateway, source)
	if !ok || !receipt.matches(reader) {
		return report
	}
	revision := reader.currentKeyRevision(ctx)
	// Restarts reuse a container ID. Only display the receipt for the same running incarnation.
	now, err := docker(ctx, "container", "inspect", "--format", `{{if eq .State.Status "running"}}{{.State.StartedAt}}{{end}}`, id)
	if err != nil || now != source["started"] {
		return report
	}
	return report + receipt.describe(lang, revision)
}

// verify is a keys-only GET. Its first endpoint supplies the key's ModRevision.
func (b EndpointBinding) currentKeyRevision(ctx context.Context) int64 {
	reply, err := b.execute(ctx, wire.Request{Operation: "verify"})
	if err != nil || reply.Revision < 0 || len(reply.Endpoints) == 0 || len(b.Backend.Endpoints) == 0 {
		return -1
	}
	ep := reply.Endpoints[0]
	if ep.Key != b.Key || ep.Prefix || ep.URL != b.Backend.Endpoints[0] ||
		ep.ClusterID != canonicalCluster(b.Backend.ClusterID) || ep.Found != (reply.Revision > 0) {
		return -1
	}
	return reply.Revision
}

func canonicalCluster(raw string) string {
	id, err := strconv.ParseUint(raw, 16, 64)
	if err != nil || id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 16)
}

func (c configReceipt) matches(b EndpointBinding) bool {
	// Only PID 1 shares the lifetime identified by Docker StartedAt. A supervisor may replace its children.
	if c.PID != 1 || c.Schema != 1 || c.Source != "etcd" || c.Key != b.Key || c.ObservedRevision < 0 || c.AppliedRevision < 0 {
		return false
	}
	if c.ClusterID == "" {
		return c.State == "local" && c.AppliedRevision == 0 && c.ObservedRevision == 0
	}
	if c.ClusterID != canonicalCluster(b.Backend.ClusterID) {
		return false
	}
	switch c.State {
	case "applied":
		return c.ObservedRevision > 0 && c.AppliedRevision == c.ObservedRevision
	case "local":
		return c.AppliedRevision == 0
	case "rejected", "restart_required":
		return c.ObservedRevision == 0 || c.AppliedRevision <= c.ObservedRevision
	default:
		return false
	}
}

func (c configReceipt) describe(lang locale.Language, current int64) string {
	var state string
	switch c.State {
	case "applied":
		state = lang.Text("applied", "已采纳")
	case "rejected":
		state = lang.Text("reload rejected", "更新被拒绝")
	case "restart_required":
		state = lang.Text("restart required", "需要重启")
	case "local":
		state = lang.Text("using local configuration", "使用本地配置")
	}
	var key string
	switch {
	case current < 0:
		key = lang.Text("current key revision unavailable", "无法确认键的当前修订号")
	case current == 0:
		key = lang.Text("key absent", "键不存在")
	default:
		key = fmt.Sprintf(lang.Text("current key revision %d", "键的当前修订号 %d"), current)
		if c.State == "applied" && current == c.AppliedRevision {
			key += lang.Text(" (latest applied)", "（已采纳最新版本）")
		} else if current > c.ObservedRevision {
			key += lang.Text(" (pending)", "（待采纳）")
		}
	}
	return fmt.Sprintf(lang.Text("  process configuration: %s (observed revision %d, applied revision %d, %s)\n", "  进程配置：%s（已观察修订号 %d，已采纳修订号 %d，%s）\n"), state, c.ObservedRevision, c.AppliedRevision, key)
}
