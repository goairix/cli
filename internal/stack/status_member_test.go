package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestStatusProbesOnlyRunningOwnedEtcdMembers(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const project = "goairix-demo"
	const member = "etcd-shared-1"
	writeTestFile(t, filepath.Join(root, ".goairix", "project"), project)
	bin := t.TempDir()
	const script = `#!/bin/sh
case "$1 $2" in
  "info --format") echo daemon ;;
  "ps -a") if test -n "$MEMBER_STATE"; then echo goairix-demo-etcd-shared-1; fi ;;
  "network ls") ;;
  "container inspect") printf '"immutable-member-id" %s "%s"\n' "$LABELS" "$MEMBER_STATE" ;;
  "exec "*) echo "$2" >> "$PROBES"; exit 1 ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	r, err := readRuntime(t.Context(), root, project)
	if err != nil {
		t.Fatal(err)
	}
	r.Managed = map[string]Backend{"shared": {ClusterID: "1"}}
	c := clusterRecord{Project: project, Alias: "shared", Phase: "established", ClusterID: "1", Volumes: map[string]string{member: "vol"}}
	if err := os.MkdirAll(r.history, 0700); err != nil {
		t.Fatal(err)
	}
	if err := c.save(r.history); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ stage, state, want string }{
		{"stopped", "", ""},
		{"applied", "exited", ""},
		{"applied", "running", "immutable-member-id"},
	} {
		t.Run(tc.stage+"-"+tc.state, func(t *testing.T) {
			name := project + "-" + member
			if tc.state != "" {
				rec := resourceRecord{Kind: "container", Name: name, Service: member, Operation: "op", Input: "digest", ID: "immutable-member-id"}
				r.Resources[name] = []resourceRecord{rec}
				labels, err := json.Marshal(resourceLabels(r.Owner, rec))
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("LABELS", string(labels))
			}
			t.Setenv("MEMBER_STATE", tc.state)
			probes := filepath.Join(t.TempDir(), "probes")
			writeTestFile(t, probes, "")
			t.Setenv("PROBES", probes)
			if err := r.save(tc.stage); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := Status(t.Context(), root, locale.English, &out); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(probes)
			if err != nil || strings.TrimSpace(string(data)) != tc.want {
				t.Fatalf("etcd probe targets %q, want %q: %v", data, tc.want, err)
			}
		})
	}
}
