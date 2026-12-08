package stack

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestProcessConfigurationStatus(t *testing.T) {
	dir := t.TempDir()
	const key = "/config/shop"
	const url = "https://etcd:2379"
	const start = "2026-03-01T08:01:23.123456789Z"
	const current = `{"Endpoints":[{"URL":"https://etcd:2379","Key":"/config/shop","ClusterID":"ab","Found":true}],"Revision":18}`
	writeTestFile(t, filepath.Join(dir, "docker"), `#!/bin/sh
case "$1" in
  run) /bin/cat > "$REQUEST"; echo "$REPLY";;
  container) [ "$5" = "immutable-id" ] && echo "$STARTED";;
esac
`)
	if err := os.Chmod(filepath.Join(dir, "docker"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("STARTED", start)
	request := filepath.Join(dir, "request")
	t.Setenv("REQUEST", request)
	t.Setenv("READER", "fixture-read-user")
	t.Setenv("PASSWORD", "fixture-read-secret")
	auth := Auth{UsernameEnv: "READER", PasswordEnv: "PASSWORD"}
	m := Manifest{
		Backends:     map[string]Backend{"shared": {Mode: "external", Endpoints: []string{url}, ClusterID: "00AB"}},
		ConfigCenter: &ConfigCenter{Backend: "shared", Auth: auth, PublishAuth: Auth{UsernameEnv: "WRITER"}},
		Services:     map[string]Service{"shop": {ConfigKey: key}},
		Gateway:      &Gateway{Mode: "managed", ConfigFrom: ConfigFrom{Type: "etcd", Backend: "shared", Key: key, Auth: auth}},
	}
	r := runtimeState{dir: dir, ObservedManifest: m, Observer: EtcdRuntime{Network: "test", HelperImage: "helper"}}
	for _, tc := range []struct {
		name, state       string
		observed, applied int64
		reply, want       string
	}{
		{"latest", "applied", 18, 18, current, "latest applied"},
		{"pending", "applied", 16, 16, current, "revision 18 (pending)"},
		{"rejected", "rejected", 18, 16, current, "reload rejected (observed revision 18, applied revision 16"},
		{"restart", "restart_required", 18, 16, current, "restart required (observed revision 18, applied revision 16"},
		{"local", "local", 0, 0, current, "using local configuration"},
		{"deleted", "local", 19, 0, `{"Endpoints":[{"URL":"https://etcd:2379","Key":"/config/shop","ClusterID":"ab","Found":false}]}`, "key absent"},
		{"unreadable", "applied", 17, 17, `{"Error":"SENSITIVE"}`, "current key revision unavailable"},
		{"wrong cluster", "applied", 18, 18, strings.Replace(current, "ab", "ac", 1), "current key revision unavailable"},
		{"invalid state", "SENSITIVE", 18, 18, current, ""},
		{"missing revision", "applied", 0, 0, current, ""},
		{"wrong binding", "applied", 17, 17, current, ""},
		{"wrong receipt cluster", "applied", 17, 17, current, ""},
		{"wrong receipt key", "applied", 17, 17, current, ""},
		{"old mount", "applied", 17, 17, current, ""},
		{"old process", "applied", 17, 17, current, ""},
		{"restart during probe", "applied", 17, 17, current, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := tc.name == "latest"
			alias := "shop"
			if gateway {
				alias = "gateway"
			}
			path := filepath.Join(dir, "status-"+alias)
			receipt := configReceipt{Schema: 1, PID: 1, Source: "etcd", Key: key, ClusterID: "ab", State: tc.state, ObservedRevision: tc.observed, AppliedRevision: tc.applied}
			source := map[string]string{"started": start, "status-mount": path, "GOAIRIX_CONFIG_STATUS_FILE": configStatusFile, "CONFIG_CENTER_TYPE": "etcd", "CONFIG_CENTER_ETCD_ENDPOINTS": url, "CONFIG_CENTER_ETCD_KEY": key}
			switch tc.name {
			case "local":
				receipt.ClusterID = ""
			case "wrong receipt cluster":
				receipt.ClusterID = "ac"
			case "wrong receipt key":
				receipt.Key = "/wrong"
			case "wrong binding":
				source["CONFIG_CENTER_ETCD_ENDPOINTS"] = "https://elsewhere"
			case "old mount":
				delete(source, "status-mount")
			case "restart during probe":
				t.Setenv("STARTED", start+"-changed")
			}
			t.Setenv("REPLY", tc.reply)
			b, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(path, "config.json")
			writeTestFile(t, file, string(b))
			stamp, err := time.Parse(time.RFC3339Nano, start)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "old process" {
				stamp = stamp.Add(-time.Second)
			}
			if err = os.Chtimes(file, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			got := r.configStatus(t.Context(), "immutable-id", alias, source, gateway, locale.English)
			if !strings.Contains(got, "etcd key") || strings.Contains(got, "SENSITIVE") || strings.Contains(got, "fixture-read") || strings.Contains(got, "process configuration:") != (tc.want != "") || !strings.Contains(got, tc.want) {
				t.Fatal(got)
			}
			if tc.want == "" {
				return
			}
			req, err := os.ReadFile(request)
			var op wire.Request
			if err != nil || json.Unmarshal(req, &op) != nil || op.Operation != "verify" || op.Key != key || op.Prefix || op.CheckWrite || op.Username != "fixture-read-user" || len(op.Document) != 0 {
				t.Fatal("expected keys-only verification using the config reader")
			}
		})
	}
}

func TestReceiptFileBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, data := range []string{strings.Repeat(" ", 8192) + "{}", "[]", "not JSON"} {
		writeTestFile(t, path, data)
		if _, ok := readConfigReceipt(dir, time.Time{}); ok {
			t.Fatal("accepted invalid receipt")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "other"), "{}")
	if err := os.Symlink("other", path); err != nil {
		t.Fatal(err)
	}
	if _, ok := readConfigReceipt(dir, time.Time{}); ok {
		t.Fatal("followed receipt symlink")
	}
}

func TestDockerConfigReceiptAfterRestart(t *testing.T) {
	if os.Getenv("GOAIRIX_STACK_E2E") != "1" {
		t.Skip("set GOAIRIX_STACK_E2E=1 for Docker")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := ServicePlan{Environment: map[string]string{"GOAIRIX_CONFIG_STATUS_FILE": configStatusFile}}
	if err := s.mountConfigStatus(dir, "shop"); err != nil {
		t.Fatal(err)
	}
	const publish = `printf '{"schema":1,"pid":%d,"source":"etcd","key":"/key","state":"local","observed_revision":0,"applied_revision":0}\n' "$$" > "$GOAIRIX_CONFIG_STATUS_FILE"`
	// The second process deliberately leaves the first process's receipt in place.
	id, err := docker(t.Context(), "run", "-d", "--network=none", "--user", "65532:65532", "-e", "CONFIG_CENTER_TYPE=etcd", "-e", "GOAIRIX_CONFIG_STATUS_FILE="+configStatusFile, "-v", s.Volumes[0], builderTag,
		"sh", "-c", `test -e "$GOAIRIX_CONFIG_STATUS_FILE" || `+publish+`; exec sleep 120`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := docker(context.Background(), "rm", "-f", id); err != nil {
			t.Error(err)
		}
	})
	check := func() bool {
		t.Helper()
		source := containerSources(t.Context(), id, false)
		path := filepath.Join(dir, "status-shop")
		if source["status-mount"] != path || source["GOAIRIX_CONFIG_STATUS_FILE"] != configStatusFile {
			t.Fatal("receipt directory was not mounted as rendered")
		}
		start, err := time.Parse(time.RFC3339Nano, source["started"])
		if err != nil {
			t.Fatal(err)
		}
		receipt, ok := readConfigReceipt(path, start)
		return ok && receipt.matches(EndpointBinding{Key: "/key"})
	}
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("running process receipt unavailable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := docker(t.Context(), "restart", "-t", "0", id); err != nil {
		t.Fatal(err)
	}
	if check() {
		t.Fatal("accepted stale receipt after container restart")
	}
	if _, err := docker(t.Context(), "exec", id, "sh", "-c", publish); err != nil {
		t.Fatal(err)
	}
	if check() {
		t.Fatal("accepted fresh receipt from a child that already exited")
	}
}

func TestSupervisedProcessReceipt(t *testing.T) {
	for _, pid := range []string{"", `,"pid":12`, `,"pid":1`} {
		doc := `{"schema":1,"source":"etcd","key":"/key","cluster_id":"ab","state":"applied","applied_revision":3,"observed_revision":3` + pid + `}`
		var c configReceipt
		if err := json.Unmarshal([]byte(doc), &c); err != nil {
			t.Fatal(err)
		}
		ok := c.matches(EndpointBinding{Key: "/key", Backend: Backend{ClusterID: "ab"}})
		if ok != (pid == `,"pid":1`) {
			t.Errorf("wrong process identity result for pid field %q", pid)
		}
	}
}
