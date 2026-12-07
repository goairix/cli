package stack

import (
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestStackKeyUses(t *testing.T) {
	doc := KeyUse{ClusterID: "001a", Kind: "config", Owner: "orders", Key: "/config/order"}
	for _, tc := range []struct {
		kind, key, cluster string
		conflict           bool
	}{
		{"config", "/config/order", "1a", true}, {"config", "/config/order", "b", false}, {"config", "/config//order", "1a", false},
		{"http", "/config", "1a", true}, {"grpc", "config", "1a", true}, {"http", "/config-old", "1a", false},
		{"config", "/goairix/stack-init/record", "b", true}, {"http", "/goairix", "b", true}, {"grpc", "goairix/stack-init/x", "b", true},
	} {
		err := ValidateKeyUses([]KeyUse{doc, {ClusterID: tc.cluster, Kind: tc.kind, Key: tc.key, Owner: "gateway"}})
		if (err != nil) != tc.conflict {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	if !inConfigDirectory("/config", "/config/x") || inConfigDirectory("/config", "/config-old/x") || inConfigDirectory("/config", "/config") || inConfigDirectory("", "/config/x") {
		t.Fatal("writable directory boundary")
	}
	err := ValidateKeyUses([]KeyUse{{ClusterID: "1a", Kind: "http", Key: "/one", Owner: "web"}, {ClusterID: "1a", Kind: "grpc", Key: "/one/two", Owner: "grpc"}})
	if err == nil || !strings.Contains(err.Error(), "web") || !strings.Contains(err.Error(), "grpc") {
		t.Fatal(err)
	}
}

func TestRegistryPoolDecode(t *testing.T) {
	row, err := wire.DecodePoolRecord("/http/order/", "/http/order/one", []byte(`{"id":"one","service_name":"order","host":"192.0.2.1","port":8080,"metadata":{"secret":"credentials"}}`), 42)
	if err != nil || row.Address != "192.0.2.1:8080" || row.Lease != 42 {
		t.Fatalf("%+v %v", row, err)
	}
	for _, raw := range []string{`{}`, `{"id":"two","service_name":"order","host":"127.0.0.1","port":1234}`, `{"id":"one","service_name":"other","host":"127.0.0.1","port":1234}`} {
		if _, err := wire.DecodePoolRecord("/http/order/", "/http/order/one", []byte(raw), 42); err == nil {
			t.Fatal("accepted invalid record")
		}
	}
}

func TestRegistryProtocolRecords(t *testing.T) {
	row, err := wire.DecodeInstanceRecord("grpc", "/grpc/", "/grpc/User.Hello/abc", []byte(`{"instance_id":"abc","service_name":"User.Hello","address":"[::1]:4321"}`), 42)
	if err != nil || row.Service != "User.Hello" || row.Address != "[::1]:4321" || row.Port != 4321 || row.Lease != 42 {
		t.Fatalf("%+v %v", row, err)
	}
	if _, err := wire.DecodeInstanceRecord("grpc", "/grpc/", "/grpc/u/abc", []byte(`{"instance_id":"another","address":"[::1]:4321"}`), 42); err == nil {
		t.Fatal("accepted mismatched ID")
	}
}

func TestStackOfflineEtcdSecurity(t *testing.T) {
	plain := Backend{Mode: "external", ClusterID: "a", Endpoints: []string{"http://host:2379"}}
	svc := Service{ConfigKey: "/cfg/o"}
	m := Manifest{Backends: map[string]Backend{"shared": plain}, ConfigCenter: &ConfigCenter{Backend: "shared", KeyPrefix: "/cfg", Auth: Auth{UsernameEnv: "READER", PasswordEnv: "PASSWORD"}}, Services: map[string]Service{"order": svc}}
	if err := ValidateManifestKeyUses(m); err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatal(err)
	}
	m.ConfigCenter.Auth = Auth{}
	m.ConfigCenter.PublishAuth = Auth{UsernameEnv: "WRITER", PasswordEnv: "PASSWORD"}
	if err := ValidateManifestKeyUses(m); err == nil || !strings.Contains(err.Error(), "publish") {
		t.Fatal(err)
	}
}
