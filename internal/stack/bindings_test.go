package stack

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStackBindings(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	serviceFixture(t, filepath.Join(base, "order"), "orders", "example.com/orders")
	m := Manifest{SchemaVersion: 1, Name: "dev", Services: map[string]Service{"order": {Path: "../order"}}}
	p, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	s := p.Services[0]
	if s.Name != "orders" || !s.HTTPEnabled || s.Environment["SERVER_HTTP_HOST"] != "0.0.0.0" || !strings.Contains(string(s.Config), "max_name_runes") {
		t.Fatalf("bad resolved service: %s", s.Config)
	}
	m.Services["order"] = Service{Path: "../order", GRPC: &GRPCBinding{Register: true}}
	m.Backends = map[string]Backend{"db": {Driver: "etcd", Mode: "managed", Members: 1}}
	m.Registry = &Registry{GRPC: &RegistryBinding{Backend: "db", Prefix: "/grpc"}}
	if _, err := BuildPlan(root, m); err == nil {
		t.Fatal("accepted gRPC registration without component")
	}
}
