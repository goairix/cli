package stack

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestManagedStatusProbesConfiguredGatewayPrefix(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeTestFile(t, filepath.Join(root, ".goairix", "project"), "goairix-demo")
	bin := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "info --format") echo daemon ;;
  "ps -a") echo goairix-demo-gateway ;;
  "network ls") ;;
  "container inspect")
    case "$5" in
      goairix-demo-gateway) printf '"gateway" %s "running"\n' "$LABELS" ;;
      gateway)
        if [ -n "$BLOCK_INSPECT" ]; then > "$BLOCK_INSPECT"; exec /bin/sleep 10; fi
        printf '"mount=%s"\n"CONFIG_CENTER_TYPE=%s"\n"CONFIG_CENTER_ETCD_KEY=/cfg/gateway"\n"CONFIG_CENTER_ETCD_ENDPOINTS=https://kv:2379"\n' "$MOUNT" "$MODE" ;;
      *) exit 2 ;;
    esac ;;
  "run --rm") /bin/cat > "$REQUEST"; echo "$REPLY" ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	r, err := readRuntime(t.Context(), root, "goairix-demo")
	if err != nil {
		t.Fatal(err)
	}
	rec := resourceRecord{Kind: "container", Name: r.Project + "-gateway", ID: "gateway", Operation: "op", Input: "digest", Service: "gateway"}
	r.Resources[rec.Name] = []resourceRecord{rec}
	labels, err := json.Marshal(resourceLabels(r.Owner, rec))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABELS", string(labels))
	if err := os.MkdirAll(r.history, 0700); err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests <- req.RequestURI
		if req.URL.Path != "/v1/passport/hello" && req.URL.Path != "/v2/passport/hello" && req.URL.Path != "/passport/hello" {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte("passport-service"))
	}))
	defer server.Close()
	g := &Gateway{Mode: "managed", Listen: strings.TrimPrefix(server.URL, "http://"), Discovery: "static"}
	r.AppliedManifest = Manifest{
		Gateway:  g,
		Backends: map[string]Backend{"edge": {Mode: "external", Endpoints: []string{"https://kv:2379"}, ClusterID: "ab"}},
		Services: map[string]Service{"passport": {HTTP: &HTTPBinding{
			Route: &Route{Prefix: "/passport"},
			Probe: &RouteProbe{Path: "/passport/hello?lang=zh", Contains: "passport-service"},
		}}},
	}
	r.Observer = EtcdRuntime{HelperImage: "helper", Network: "net"}
	file, err := immutableConfig(r.dir, "gateway", []byte("server: {route_prefix: /v1///}\n"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOUNT", file)
	requestLog := filepath.Join(root, "request.json")
	t.Setenv("REQUEST", requestLog)
	t.Setenv("EDGE_READER", "reader")
	t.Setenv("EDGE_SECRET", "fixture")
	for _, tc := range []struct{ name, mode, reply, want string }{
		{"mounted file", "static", "", "/v1/passport/hello?lang=zh"},
		{"remote config", "etcd", `{"Revision":19,"RoutePrefix":"/v2"}`, "/v2/passport/hello?lang=zh"},
		{"old helper", "etcd", `{"Revision":19}`, ""},
		{"missing read permission", "etcd", `{"Error":"unavailable"}`, ""},
		{"default prefix", "etcd", `{"Revision":19,"RoutePrefix":""}`, "/passport/hello?lang=zh"},
		{"unsafe prefix", "etcd", `{"Revision":19,"RoutePrefix":"/../escape"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MODE", tc.mode)
			t.Setenv("REPLY", tc.reply)
			g.ConfigFrom = ConfigFrom{Type: "file"}
			if tc.mode == "etcd" {
				g.ConfigFrom = ConfigFrom{Type: "etcd", Backend: "edge", Key: "/cfg/gateway", Auth: Auth{UsernameEnv: "EDGE_READER", PasswordEnv: "EDGE_SECRET"}}
			}
			if err := r.save("applied"); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := Status(t.Context(), root, locale.English, &out); err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && !strings.Contains(out.String(), ": verified (HTTP 200") {
				t.Errorf("forwarding failed: %s", out.String())
			}
			if tc.want == "" && !strings.Contains(out.String(), "gateway route prefix unavailable") {
				t.Errorf("unknown config: %s", out.String())
			}
			var got string
			select {
			case got = <-requests:
			default:
			}
			if got != tc.want {
				t.Errorf("gateway received %q, want %q", got, tc.want)
			}
			if tc.mode == "etcd" {
				var req wire.Request
				data, err := os.ReadFile(requestLog)
				if err != nil || json.Unmarshal(data, &req) != nil || req.Operation != "route-prefix" || req.CheckWrite || req.Prefix || req.Key != "/cfg/gateway" || req.Username != "reader" {
					t.Errorf("expected read-only prefix projection: %v", err)
				}
			}
		})
	}
	t.Run("closed output cancels shared inspect", func(t *testing.T) {
		if err := r.save("applied"); err != nil {
			t.Fatal(err)
		}
		started := filepath.Join(root, "inspect-started")
		t.Setenv("BLOCK_INSPECT", started)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }()
		done := make(chan error, 1)
		go func() {
			err := Status(ctx, root, locale.English, writer)
			_ = writer.CloseWithError(err)
			done <- err
		}()
		if _, err := bufio.NewReader(reader).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		for {
			if _, err := os.Stat(started); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("container inspect did not start")
			case <-time.After(10 * time.Millisecond):
			}
		}
		_ = reader.Close()
		select {
		case err := <-done:
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			cancel()
			<-done
			t.Fatal("Docker inspect outlived the closed status report")
		}
	})
}

func TestManagedRoutePrefixPathValidation(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{"server: {}", ""},
		{"server: {route_prefix: /}", ""},
		{"Server: {Route_Prefix: /api/v1///}", "/api/v1"},
	} {
		if got, err := wire.GatewayRoutePrefix([]byte(tc.doc)); err != nil || got != tc.want {
			t.Errorf("got %q (%v), want %q", got, err, tc.want)
		}
	}
	for _, raw := range []string{"//host", "https://host/api", "/v1/../outside", "/v1/%2e", "/v1?change", "/v1#fragment", "/v1\\hello"} {
		if _, err := wire.CleanGatewayRoutePrefix(raw); err == nil {
			t.Errorf("accepted unsafe prefix %q", raw)
		}
	}
}

func TestPrefixedProbeBearerAndRedirect(t *testing.T) {
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		if r.URL.Path != "/elsewhere" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}
	}))
	defer server.Close()
	probe := RouteProbe{Path: "/v1/passport/hello", Contains: "upstream", BearerEnv: "TEST_PROBE_TOKEN"}
	t.Setenv("TEST_PROBE_TOKEN", "fixture")
	if got := gatewayProbe(t.Context(), server.URL, probe, locale.English); !strings.Contains(got, "requires HTTPS") || len(requests) != 0 {
		t.Fatalf("HTTP bearer probe: %s (%d requests)", got, len(requests))
	}
	probe.BearerEnv = ""
	if got := gatewayProbe(t.Context(), server.URL, probe, locale.English); !strings.Contains(got, "HTTP 302") || len(requests) != 1 || <-requests != probe.Path {
		t.Errorf("redirect probe: %s", got)
	}
}
