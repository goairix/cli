package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackClusterRecovery(t *testing.T) {
	t.Run("WrongMemberID", func(t *testing.T) {
		bin := t.TempDir()
		script := `#!/bin/sh
printf '%s\n' '[{"Status":{"header":{"cluster_id":17,"member_id":2},"leader":1}}]'
`
		if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		c := clusterRecord{Phase: "established", ClusterID: "11", Members: map[string]string{"etcd-shared-1": "1"}, Volumes: map[string]string{"etcd-shared-1": "vol"}}
		ready, err := c.verifyMembers(t.Context(), map[string]string{"etcd-shared-1": "container-id"})
		if err == nil || ready || !strings.Contains(err.Error(), "identity mismatch") || c.Members["etcd-shared-1"] != "1" {
			t.Fatalf("unexpected acceptance or record change: %v %v %+v", ready, err, c)
		}
	})

	rec := clusterRecord{Owner: "owner", Daemon: "daemon", Project: "shop", Alias: "shared", Phase: "established", Volumes: map[string]string{"shared-1": "vol-id"}}
	if err := rec.check("owner", "daemon", "shop", "shared", 3); err == nil {
		t.Fatal("resized established cluster")
	}
	if err := rec.check("other", "daemon", "shop", "shared", 1); err == nil {
		t.Fatal("adopted other stack's cluster")
	}
	if err := rec.check("owner", "daemon", "shop", "shared", 1); err != nil {
		t.Fatal(err)
	}
}
