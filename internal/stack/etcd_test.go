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

func TestExecuteBatchSingleContainer(t *testing.T) {
	bin := t.TempDir()
	countFile := filepath.Join(bin, "calls.log")
	script := `#!/bin/sh
echo "call" >> "` + countFile + `"
printf '%s\n' '{"Batch":[{"Endpoints":[{"URL":"http://etcd:2379","ClusterID":"abcd","Key":"/cfg/a","Found":true}]},{"Endpoints":[{"URL":"http://etcd:2379","ClusterID":"abcd","Key":"/cfg/b","Found":true}]}]}'
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	rt := EtcdRuntime{Network: "goairix-shop-net", HelperImage: "helper-img"}
	backend := Backend{Endpoints: []string{"http://etcd:2379"}, ClusterID: "abcd"}
	bindings := []EndpointBinding{
		{BackendName: "shared", Purpose: "a config read", Key: "/cfg/a", Backend: backend, Runtime: rt},
		{BackendName: "shared", Purpose: "b config read", Key: "/cfg/b", Backend: backend, Runtime: rt},
	}
	reqs := []wire.Request{{Operation: "verify"}, {Operation: "verify"}}
	results, err := executeBatch(t.Context(), bindings, reqs)
	if err != nil {
		t.Fatalf("executeBatch: %v", err)
	}
	if len(results) != 2 || len(results[0].Endpoints) != 1 || len(results[1].Endpoints) != 1 {
		t.Fatalf("unexpected batch results: %+v", results)
	}
	raw, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if calls := len(strings.Fields(string(raw))); calls != 1 {
		t.Fatalf("expected 1 docker run call for batched same-network queries, got %d", calls)
	}
}

func TestCheckListenUsesLightweightHelper(t *testing.T) {
	bin := t.TempDir()
	argsFile := filepath.Join(bin, "args.log")
	script := `#!/bin/sh
echo "$@" >> "` + argsFile + `"
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	if err := checkListen(t.Context(), "helper-img", "golang-builder", "cid-1", "0.0.0.0", 8080); err != nil {
		t.Fatalf("checkListen with helper: %v", err)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "helper-img tcp 127.0.0.1:8080 2000") || strings.Contains(string(raw), "golang-builder") {
		t.Fatalf("expected lightweight helper tcp probe, got:\n%s", raw)
	}
}
