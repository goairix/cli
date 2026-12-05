package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A health-only process must run even when all business listeners and external services are disabled.
func TestHealthOnlyProcess(t *testing.T) {
	t.Chdir(t.TempDir())
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().(*net.TCPAddr)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	contents := fmt.Sprintf(`app: {name: health-check}
hello: {max_name_runes: 64}
server:
  health: {enabled: true, port: %d}
  http: {enabled: false}
  grpc: {enabled: false}
  websocket: {enabled: false}
  event: {enabled: false}
gateway: {enabled: false}
etcd: {grpc: {enabled: false}}
database: {enabled: false}
redis: {enabled: false}
storage: {enabled: false}
message_queue: {enabled: false}
monitor: {enabled: false}
`, address.Port)
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, file) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for ctx.Err() == nil {
		c, err := net.DialTimeout("tcp4", address.String(), 100*time.Millisecond)
		if err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		b, err := io.ReadAll(c)
		_ = c.Close()
		if err != nil || string(b) != "running" {
			t.Fatalf("health listener returned %q, %v", b, err)
		}
		return
	}
	t.Fatal("health listener did not start")
}
