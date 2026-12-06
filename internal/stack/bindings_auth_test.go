package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestStackBindingsCredentials(t *testing.T) {
	m := Manifest{Backends: map[string]Backend{"plain": {Mode: "external", Endpoints: []string{"http://plain:2379"}, ClusterID: "abc"}}, ConfigCenter: &ConfigCenter{Backend: "plain", KeyPrefix: "/cfg"}, Registry: &Registry{HTTP: &RegistryBinding{Backend: "plain", Prefix: "/http"}, GRPC: &RegistryBinding{Backend: "plain", Prefix: "/grpc"}}, Gateway: &Gateway{Mode: "managed", Discovery: "registry"}}
	s := ServicePlan{HTTPEnabled: true, GRPCEnabled: true, Environment: map[string]string{}, SecretRefs: map[string]string{}, Binding: Service{ConfigKey: "/cfg/o", HTTP: &HTTPBinding{Route: &Route{Prefix: "/o"}}, GRPC: &GRPCBinding{Register: true}}}
	p := scaffold.Project{Components: []string{"http", "grpc-server", "registry", "gateway", "config-center"}}
	doc := map[string]any{}
	for _, section := range []string{"gateway.etcd", "config_center.etcd", "etcd.grpc"} {
		if err := put(doc, section+".username", "former-account"); err != nil {
			t.Fatal(err)
		}
		if err := put(doc, section+".password", "old-secret"); err != nil {
			t.Fatal(err)
		}
	}
	_ = put(doc, "gateway.ETCD.PassWord", "mixed-case-secret")
	if err := s.resolveBindings(t.TempDir(), m, p, doc); err != nil {
		t.Fatal(err)
	}
	if at(doc, "gateway.ETCD.PassWord") != "" {
		t.Fatal("retained case-insensitive alternate spelling")
	}
	for _, section := range []string{"gateway.etcd", "config_center.etcd", "etcd.grpc"} {
		if at(doc, section+".username") != "" || at(doc, section+".password") != "" {
			t.Errorf("%s retained previous identity", section)
		}
	}
}

func TestStackEtcdTLSBeforeDial(t *testing.T) {
	for _, tc := range []struct {
		name       string
		eps        []string
		ca         []byte
		user, pass string
	}{
		{"mixed authenticated", []string{"https://127.0.0.1:1", "http://127.0.0.1:1"}, nil, "real", "private-secret"},
		{"mixed CA", []string{"https://127.0.0.1:1", "http://127.0.0.1:1"}, []byte("ca"), "", ""},
		{"noncanonical", []string{"HTTPS://127.0.0.1:1"}, nil, "u", "private-secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := wire.Execute(t.Context(), wire.Request{Operation: "verify", Key: "/k", ClusterID: "a", Endpoints: tc.eps, Username: tc.user, Password: tc.pass, CA: tc.ca})
			if err == nil || strings.Contains(err.Error(), "private-secret") || (!strings.Contains(err.Error(), "requires TLS") && !strings.Contains(err.Error(), "invalid etcd endpoint")) {
				t.Fatal(err)
			}
		})
	}
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ca.pem"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	b := EndpointBinding{Root: root, Purpose: "reader", Key: "/document", Runtime: EtcdRuntime{Network: "unused", HelperImage: "unused"}, Backend: Backend{ClusterID: "a", TLS: TLS{CAFile: "ca.pem"}, Endpoints: []string{"https://127.0.0.1:1"}}}
	if _, err := VerifyEndpoints(context.Background(), b); err == nil || !strings.Contains(err.Error(), "empty CA") {
		t.Fatal(err)
	}
	m := Manifest{Backends: map[string]Backend{"unbound": {Mode: "external", Endpoints: []string{"http://unreachable:2379"}, ClusterID: "a"}}}
	if err := VerifyStackEtcd(context.Background(), root, m, EtcdRuntime{}); err != nil {
		t.Fatal(err)
	}
}
