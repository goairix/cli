package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackManifest(t *testing.T) {
	for _, tc := range []struct {
		extra string
		valid bool
	}{
		{"", true},
		{"backends:\n  shared: {driver: etcd, mode: managed, members: 3}\nconfigCenter: {backend: shared, keyPrefix: /dev/cfg}\nregistry:\n  grpc: {backend: shared, prefix: /dev/grpc}\n", true},
		{"more: 1\n", false}, {"name: duplicate\n", false}, {"backends:\n  shared: {driver: etcd, mode: managed, members: 2}\n", false},
		{"registry:\n  http: {backend: missing, prefix: /http}\n", false}, {"---\nschemaVersion: 1\n", false},
	} {
		t.Run(strings.TrimSpace(tc.extra), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "goairix.stack.yaml"), []byte("schemaVersion: 1\nname: shop-dev\n"+tc.extra), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(root)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t, err=%v", tc.valid, err)
			}
		})
	}
}
