package integration

import (
	"github.com/goairix/cli/internal/scaffold"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Containers have unique ports and no persistent volume; external fixtures may
// be supplied on machines running the service daemons directly.
func TestDataComponents(t *testing.T) {
	fixtures := []struct {
		key, image, port string
		env              []string
	}{
		{"MYSQL", "mysql:8.4", "3306", []string{"MYSQL_DATABASE=hello", "MYSQL_ROOT_PASSWORD=fixture", "MYSQL_ROOT_HOST=%"}},
		{"POSTGRES", "postgres:17-alpine", "5432", []string{"POSTGRES_DB=hello", "POSTGRES_PASSWORD=fixture"}},
		{"REDIS", "redis:7-alpine", "6379", nil},
		{"RABBIT", "rabbitmq:4-alpine", "5672", nil},
	}
	root := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "data-test", "corp.example/data/v2", []string{"http", "database", "redis", "storage", "mq", "observability"})
	if err != nil {
		t.Fatal(err)
	}
	if err = scaffold.Create(t.Context(), root, p); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, p.Name)
	probe, err := os.ReadFile("testdata/data.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "internal/di/data_test.go"), probe, 0644); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		addr := os.Getenv("GOAIRIX_TEST_" + f.key)
		if addr == "" {
			if _, err := exec.LookPath("docker"); err != nil {
				t.Skip("Docker or GOAIRIX_TEST_" + f.key + " required")
			}
			args := []string{"run", "--rm", "-d", "-p", "127.0.0.1::" + f.port}
			for _, v := range f.env {
				args = append(args, "-e", v)
			}
			args = append(args, f.image)
			id := strings.TrimSpace(runAt(t, dir, "docker", args...))
			t.Cleanup(func() { runAtCleanup(t, "docker", "rm", "-f", id) })
			addr = strings.TrimSpace(runAt(t, dir, "docker", "port", id, f.port+"/tcp"))
			checks := map[string][]string{
				"MYSQL":    {"exec", id, "mysqladmin", "--protocol=tcp", "-h", "127.0.0.1", "ping"},
				"POSTGRES": {"exec", id, "pg_isready", "-q", "-h", "127.0.0.1", "-d", "hello"},
				"REDIS":    {"exec", id, "redis-cli", "PING"},
				"RABBIT":   {"logs", id},
			}
			deadline := time.Now().Add(2 * time.Minute)
			for {
				out, err := exec.CommandContext(t.Context(), "docker", checks[f.key]...).CombinedOutput()
				if err == nil && (f.key != "RABBIT" || strings.Contains(string(out), "Server startup complete")) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s readiness: %s %v", f.key, out, err)
				}
				time.Sleep(500 * time.Millisecond)
			}
			if f.key == "MYSQL" {
				t.Setenv("FIXTURE_MYSQL_PASSWORD", "fixture")
			}
		}
		t.Setenv("FIXTURE_"+f.key, addr)
		deadline := time.Now().Add(time.Minute)
		for {
			conn, e := net.DialTimeout("tcp", addr, 200*time.Millisecond)
			if e == nil {
				_ = conn.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatal(f.key, e)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	runAt(t, dir, "go", "test", "-race", "-count=1", "./internal/di", "-run", "TestRealAdapters")
}
func runAtCleanup(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Errorf("%s: %s: %v", name, out, err)
	}
}
