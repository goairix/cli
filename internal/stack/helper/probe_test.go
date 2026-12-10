package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChallengeProbe(t *testing.T) {
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("0123456789abcdef")) }))
	defer listener.Close()
	if err := challenge(t.Context(), "probe", listener.URL, "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := challenge(t.Context(), "probe", listener.URL, "fedcba9876543210"); err == nil {
		t.Fatal("accepted another challenge")
	}
}

func TestTCPProbeValidation(t *testing.T) {
	for _, tc := range []struct{ addr, timeout string }{
		{"example.com:8080", "1000"},
		{"127.0.0.1:0", "1000"},
		{"127.0.0.1:8080", "50"},
		{"127.0.0.1:8080", "70000"},
		{"bad-addr", "1000"},
	} {
		if err := challenge(t.Context(), "tcp", tc.addr, tc.timeout); err == nil {
			t.Errorf("expected tcp probe validation error for %q %q", tc.addr, tc.timeout)
		}
	}
}

func TestTCPProbeConnect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if err := challenge(t.Context(), "tcp", ln.Addr().String(), "2000"); err != nil {
		t.Fatalf("expected tcp probe to connect to listening socket: %v", err)
	}
}
