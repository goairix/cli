package services_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Exercise the published CLI entry point with an independent module and a real listener.
func TestNewHTTP(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "goairix")
	command(t, "../..", "go", "build", "-o", binary, "./cmd/goairix")
	command(t, root, binary, "new", "hello-test", "--go-module", "corp.example/platform/hello/v2", "--components", "http")
	service := filepath.Join(root, "hello-test")
	sample, err := os.ReadFile(filepath.Join(service, ".env.example"))
	if err != nil || !strings.Contains(string(sample), "SERVER_HTTP_PORT") || strings.Contains(string(sample), "INSTANCE_ID") {
		t.Fatalf("HTTP environment example: %s, %v", sample, err)
	}
	command(t, service, "go", "build", "-o", filepath.Join(root, "service"), ".")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	proc := exec.Command(filepath.Join(root, "service"))
	proc.Dir = service
	proc.Env = append(os.Environ(), "SERVER_HTTP_PORT="+strconv.Itoa(port))
	var log bytes.Buffer
	proc.Stdout = &log
	proc.Stderr = &log
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = proc.Process.Signal(syscall.SIGTERM)
		if err := proc.Wait(); err != nil {
			t.Errorf("%v: %s", err, log.String())
		}
	}()
	baseURL := "http://127.0.0.1:" + strconv.Itoa(port)
	url := baseURL + "/hello?name="
	for deadline := time.Now().Add(10 * time.Second); ; {
		resp, err := http.Get(url + "Goairix")
		if err == nil {
			data, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(string(data), "Hello, Goairix!") {
				t.Fatalf("%d %s", resp.StatusCode, data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, tc := range []struct {
		path, message string
		code          int
	}{
		{"/v1/hello?name=Goairix", "success", 200},
		{"/v1/hello", "缺少姓名", 0},
		{"/hello", "缺少姓名", 0},
		{"/hello?name=%20", "", 0},
		{"/hello?name=" + strings.Repeat("界", 64), "success", 200},
		{"/hello?name=" + strings.Repeat("界", 65), "", 0},
	} {
		resp, err := http.Get(baseURL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
			TraceID string `json:"trace_id"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		headerID := resp.Header.Get("X-Trace-Id")
		id, idErr := hex.DecodeString(body.TraceID)
		if idErr != nil || len(id) != 16 || [16]byte(id) == [16]byte{} || headerID != body.TraceID {
			t.Errorf("%s: trace_id=%q, X-Trace-Id=%q", tc.path, body.TraceID, headerID)
		}
		if err != nil || resp.StatusCode != http.StatusOK || body.Code == nil || *body.Code != tc.code || (tc.message != "" && body.Message != tc.message) {
			t.Errorf("%s: expected HTTP 200 and business code %d, got HTTP %d, body %+v: %v", tc.path, tc.code, resp.StatusCode, body, err)
		}
	}
}

func command(t *testing.T, dir, cmd string, args ...string) {
	t.Helper()
	c := exec.Command(cmd, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GOWORK=off")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", cmd, args, err, out)
	}
}

func TestTransportProjects(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "goairix")
	command(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	for _, c := range []string{"health,database", "websocket", "grpc-server", "http,grpc-client,registry", "http,gateway,config-center,observability", "grpc-server,registry,observability"} {
		t.Run(c, func(t *testing.T) {
			project := "greet-" + strings.ReplaceAll(c, ",", "-")
			command(t, root, bin, "new", project, "--go-module", "corp.example/greeter/v2", "--components", c)
			command(t, filepath.Join(root, project), "go", "test", "-race", "./...")
		})
	}
}
