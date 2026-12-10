package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestStackExternalEtcd(t *testing.T) {
	for _, url := range []string{"", "http://user:secret@host:2379", "http://host:2379/?token=secret", "ftp://host:2379", "https://host:2379/path"} {
		_, err := wire.Execute(context.Background(), wire.Request{Operation: "verify", ClusterID: "123", Endpoints: []string{url}, Key: "/key"})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe error: %v", err)
		}
	}
}

func TestLegacyGatewayConfigReaderNetwork(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nfor arg do [ \"$arg\" = edge-network ] && { echo '{}'; exit 0; }; done\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	binding := EndpointBinding{
		Purpose: gatewayConfigRead, Backend: Backend{Endpoints: []string{"http://etcd:2379"}},
		Runtime: EtcdRuntime{Network: "default", HelperImage: "helper", Networks: map[string]string{"gateway route read": "edge-network"}},
	}
	if _, err := VerifyEndpoints(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
}

func TestBuildEtcdHelperReuse(t *testing.T) {
	builder := "golang@sha256:" + strings.Repeat("a", 64)
	key := etcdHelperKey(builder)
	tag := etcdHelperImageTag(key)
	wantID := "sha256:" + strings.Repeat("b", 64)

	bin := t.TempDir()
	logFile := filepath.Join(bin, "docker.log")
	script := `#!/bin/sh
echo "$@" >> "` + logFile + `"
if [ "$1" = "image" ] && [ "$2" = "inspect" ]; then
  if [ "$5" = "` + tag + `" ]; then
    echo "` + wantID + ` ` + key + `"
    exit 0
  fi
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	got, err := BuildEtcdHelper(t.Context(), builder)
	if err != nil {
		t.Fatalf("BuildEtcdHelper: %v", err)
	}
	if got != wantID {
		t.Fatalf("got image %q, want %q", got, wantID)
	}
	logData, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "build") {
		t.Fatalf("expected cached helper image reuse without docker build, log:\n%s", logData)
	}
}

func TestBuildEtcdHelperBuildOnMiss(t *testing.T) {
	builder := "golang@sha256:" + strings.Repeat("c", 64)
	key := etcdHelperKey(builder)
	tag := etcdHelperImageTag(key)
	wantID := "sha256:" + strings.Repeat("d", 64)

	bin := t.TempDir()
	logFile := filepath.Join(bin, "docker.log")
	script := `#!/bin/sh
echo "$@" >> "` + logFile + `"
if [ "$1" = "image" ] && [ "$2" = "inspect" ]; then
  if [ "$5" = "` + tag + `" ]; then
    exit 1
  fi
  if [ "$5" = "` + wantID + `" ]; then
    echo "` + wantID + `"
    exit 0
  fi
  exit 1
fi
if [ "$1" = "build" ]; then
  shift
  while [ $# -gt 0 ]; do
    if [ "$1" = "--iidfile" ]; then
      echo "` + wantID + `" > "$2"
      shift 2
      continue
    fi
    shift
  done
  exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	got, err := BuildEtcdHelper(t.Context(), builder)
	if err != nil {
		t.Fatalf("BuildEtcdHelper: %v", err)
	}
	if got != wantID {
		t.Fatalf("got image %q, want %q", got, wantID)
	}
	logData, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logData), "build") || !strings.Contains(string(logData), helperKeyLabel+"="+key) || !strings.Contains(string(logData), "-t "+tag) {
		t.Fatalf("expected docker build with tag and key label, log:\n%s", logData)
	}
}
