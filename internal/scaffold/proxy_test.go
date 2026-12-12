package scaffold

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestValidateProxyURL(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"http://127.0.0.1:7890", "http://127.0.0.1:7890", false},
		{"https://proxy.example.com:8443", "https://proxy.example.com:8443", false},
		{"socks5://127.0.0.1:1080", "socks5://127.0.0.1:1080", false},
		{"socks5h://127.0.0.1:1080", "socks5h://127.0.0.1:1080", false},
		{"ftp://127.0.0.1:21", "", true},
		{"127.0.0.1:7890", "", true},
		{"http://", "", true},
	} {
		got, err := ValidateProxyURL(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ValidateProxyURL(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("ValidateProxyURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestProxyContextAndEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HTTPS_PROXY=http://old:8080", "http_proxy=http://old:8080"}

	// Unconfigured context leaves environment untouched.
	if url, ok := ProxySettingFromContext(context.Background()); ok || url != "" {
		t.Fatalf("unconfigured context = (%q, %v)", url, ok)
	}
	if got := ApplyContextProxyEnv(context.Background(), base); !slices.Equal(got, base) {
		t.Fatalf("unconfigured env mutated: %v", got)
	}

	// Explicit proxy URL replaces existing proxy variables.
	withProxy := ContextWithProxy(context.Background(), "http://127.0.0.1:7890")
	if url, ok := ProxySettingFromContext(withProxy); !ok || url != "http://127.0.0.1:7890" {
		t.Fatalf("withProxy = (%q, %v)", url, ok)
	}
	gotProxy := ApplyContextProxyEnv(withProxy, base)
	for _, want := range []string{"PATH=/usr/bin", "HTTP_PROXY=http://127.0.0.1:7890", "HTTPS_PROXY=http://127.0.0.1:7890", "ALL_PROXY=http://127.0.0.1:7890", "http_proxy=http://127.0.0.1:7890", "https_proxy=http://127.0.0.1:7890", "all_proxy=http://127.0.0.1:7890"} {
		if !slices.Contains(gotProxy, want) {
			t.Fatalf("missing %q in %v", want, gotProxy)
		}
	}
	for _, entry := range gotProxy {
		if strings.Contains(entry, "old:8080") {
			t.Fatalf("stale proxy remained: %v", gotProxy)
		}
	}

	// Explicit empty proxy (user answered "no") clears inherited proxy variables.
	direct := ContextWithProxy(context.Background(), "")
	if url, ok := ProxySettingFromContext(direct); !ok || url != "" {
		t.Fatalf("direct = (%q, %v)", url, ok)
	}
	gotDirect := ApplyContextProxyEnv(direct, base)
	if !slices.Equal(gotDirect, []string{"PATH=/usr/bin"}) {
		t.Fatalf("direct env = %v, want only PATH=/usr/bin", gotDirect)
	}
}

func TestDetectProxyFromCandidates(t *testing.T) {
	// Reserve and immediately close a local port to simulate an unused local port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	bad502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad502.Close()

	bad407 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer bad407.Close()

	var seenHost string
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		w.WriteHeader(http.StatusFound)
	}))
	defer good.Close()

	got := detectProxyFromCandidates(t.Context(), "http://example.invalid/go/", []string{
		"http://" + closedAddr,
		bad502.URL,
		bad407.URL,
		good.URL,
	})
	if got != good.URL || seenHost != "example.invalid" {
		t.Fatalf("detected=%q seenHost=%q, want %q / example.invalid", got, seenHost, good.URL)
	}

	if none := detectProxyFromCandidates(t.Context(), "http://example.invalid/go/", []string{
		"http://" + closedAddr,
		bad502.URL,
	}); none != "" {
		t.Fatalf("expected empty detection when all candidates fail, got %q", none)
	}
}

func TestProbeDirectAndGoModuleProbeURL(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer badSrv.Close()

	if !ProbeDirect(t.Context(), okSrv.URL) {
		t.Fatal("ProbeDirect failed on healthy server")
	}
	if ProbeDirect(t.Context(), badSrv.URL) {
		t.Fatal("ProbeDirect accepted 502 server")
	}

	t.Setenv("GOPROXY", "")
	if got := GoModuleProbeURL(t.Context()); got != "https://proxy.golang.org" {
		t.Fatalf("default GoModuleProbeURL = %q", got)
	}
	t.Setenv("GOPROXY", "https://goproxy.cn,direct")
	if got := GoModuleProbeURL(t.Context()); got != "https://goproxy.cn" {
		t.Fatalf("custom GoModuleProbeURL = %q", got)
	}
	ctxGP := ContextWithGoProxy(t.Context(), "https://goproxy.io|https://goproxy.cn,direct")
	if got := GoModuleProbeURL(ctxGP); got != "https://goproxy.io" {
		t.Fatalf("context GoModuleProbeURL = %q", got)
	}
	env := ApplyGoProxyEnv(ctxGP, []string{"PATH=/usr/bin", "GOPROXY=https://old.example"})
	if !slices.Contains(env, "GOPROXY=https://goproxy.io|https://goproxy.cn,direct") || slices.Contains(env, "GOPROXY=https://old.example") {
		t.Fatalf("ApplyGoProxyEnv = %v", env)
	}
}
