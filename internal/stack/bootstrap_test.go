package stack

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestBootstrapClearedStack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Docker fixture uses a POSIX shell")
	}
	for _, tc := range []struct {
		name, volume, container       string
		switched, expectFresh, refuse bool
	}{
		{name: "engine changed", switched: true, expectFresh: true},
		{name: "same engine emptied", expectFresh: true},
		{name: "one volume left", volume: "goairix-shop-etcd-shared-1-data", refuse: true},
		{name: "stopped service left", container: "goairix-shop-orders", refuse: true},
		{name: "other stack ignored", volume: "goairix-shop2-etcd-shared-1-data", container: "goairix-shop2-orders", expectFresh: true},
		{name: "healthy cluster retained", volume: "goairix-shop-etcd-shared-1-data\ngoairix-shop-etcd-shared-2-data"},
		{name: "engine changed with volumes", switched: true, volume: "goairix-shop-etcd-shared-1-data\ngoairix-shop-etcd-shared-2-data", refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(root, ".goairix", "daemon")
			if err := os.Mkdir(filepath.Dir(marker), 0700); err != nil {
				t.Fatal(err)
			}
			daemon := "current"
			if tc.switched {
				daemon = "previous"
			}
			if err := os.WriteFile(marker, []byte(daemon), 0600); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(`#!/bin/sh
case "$*" in
"info --format {{.ID}}") echo current;;
"volume ls -q") printf '%s\n' "$VOLUMES";;
"ps -a --format {{.Names}}") printf '%s\n' "$CONTAINERS";;
*"--filter label="*) ;;
*) exit 42;;
esac
`), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			t.Setenv("VOLUMES", tc.volume)
			t.Setenv("CONTAINERS", tc.container)
			ctx := t.Context()
			if _, err := readRuntime(ctx, root, "goairix-shop"); (err != nil) != tc.switched {
				t.Fatal("unexpected ordinary daemon check", err)
			}
			r, err := openRuntime(ctx, root, "goairix-shop", true)
			if err != nil {
				t.Fatal(err)
			}
			r.history = t.TempDir()
			c := r.newCluster("shared", 2)
			c.Phase = "established"
			if err := c.save(r.history); err != nil {
				t.Fatal(err)
			}
			if err := r.save("stopped"); err != nil {
				t.Fatal(err)
			}
			clusters := map[string]*clusterRecord{"shared": &c}
			m := Manifest{Services: map[string]Service{"orders": {}}, Backends: map[string]Backend{"shared": {Mode: "managed", Members: 2}}}
			err = r.bootstrapCleared(ctx, m, clusters)
			if tc.refuse && (err == nil || !strings.Contains(locale.Chinese.Localize(err).Error(), "仍有资源")) || !tc.refuse && err != nil {
				t.Fatalf("unexpected result: %v", err)
			}
			if (clusters["shared"].Token != c.Token) != tc.expectFresh {
				t.Fatal("incorrect cluster identity after bootstrap")
			}
			backups, err := filepath.Glob(filepath.Join(r.history, "before-bootstrap-*", "cluster-shared.json"))
			if err != nil || (len(backups) > 0) != tc.expectFresh {
				t.Fatal("unexpected archives", backups, err)
			}
		})
	}
}
