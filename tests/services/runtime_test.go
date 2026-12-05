package services_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Runtime tests use the public generator and real sockets. An optional endpoint
// lets CI run the same tests against its own disposable etcd service.
func TestLiveRuntime(t *testing.T) {
	endpoint := os.Getenv("GOAIRIX_TEST_ETCD")
	if endpoint == "" {
		if _, err := exec.LookPath("docker"); err != nil {
			t.Skip("real etcd requires Docker or GOAIRIX_TEST_ETCD")
		}
		cmd := exec.CommandContext(t.Context(), "docker", "run", "--rm", "-d", "-p", "127.0.0.1::2379", "quay.io/coreos/etcd:v3.5.21", "/usr/local/bin/etcd", "--listen-client-urls=http://0.0.0.0:2379", "--advertise-client-urls=http://127.0.0.1:2379")
		var diagnostics strings.Builder
		cmd.Stderr = &diagnostics
		id, err := cmd.Output()
		if err != nil {
			t.Fatalf("start etcd: %v: %s", err, diagnostics.String())
		}
		container := strings.TrimSpace(string(id))
		t.Cleanup(func() {
			if b, stopErr := exec.Command("docker", "rm", "-f", container).CombinedOutput(); stopErr != nil {
				t.Errorf("stop etcd: %v: %s", stopErr, b)
			}
		})
		port, err := exec.Command("docker", "port", container, "2379/tcp").Output()
		if err != nil {
			t.Fatal(err)
		}
		endpoint = strings.TrimSpace(string(port))
	}
	root := t.TempDir()
	bin := filepath.Join(root, "goairix")
	command(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	command(t, root, bin, "new", "greeter-test", "--module", "corp.example/platform/greeter/v2", "--components", "http,grpc,registry,gateway,config-center,observability,mq,database,redis,storage")
	fixture, err := os.ReadFile("testdata/runtime.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "greeter-test")
	if err = os.WriteFile(filepath.Join(project, "internal/di/acceptance_test.go"), fixture, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOAIRIX_TEST_ETCD", endpoint)
	command(t, project, "go", "test", "-race", "-mod=mod", "-count=1", "-v", "./internal/di")
}
