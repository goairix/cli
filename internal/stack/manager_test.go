package stack

import (
	"slices"
	"strings"
	"testing"
)

func TestManagerPerManagedBackend(t *testing.T) {
	m := Manifest{
		Name:         "demo",
		Backends:     map[string]Backend{"shared": {Mode: "managed", Members: 3}, "other": {Mode: "external"}},
		ConfigCenter: &ConfigCenter{Backend: "shared", KeyPrefix: "/dao/dev/config"},
		Registry: &Registry{
			HTTP: &RegistryBinding{Backend: "shared", Prefix: "/dao/dev/http"},
			GRPC: &RegistryBinding{Backend: "other", Prefix: "/other/grpc"},
		},
	}
	names, err := planComposeServices(m)
	if err != nil || !slices.Contains(names, "manager-shared-web") || slices.Contains(names, "manager-other-web") {
		t.Fatalf("services %v: %v", names, err)
	}
	env := managerEnvironments(m, "shared")[0]
	if env["key_prefix"]+env["config_prefix"] != "/dao/dev/config/" || env["key_prefix"]+env["gateway_prefix"] != "/dao/dev/http/" || env["grpc_prefix"] != "" {
		t.Fatalf("environment: %v", env)
	}
	m.Services = map[string]Service{"manager-shared-api": {}}
	if _, err = planComposeServices(m); err == nil {
		t.Fatal("manager alias collision accepted")
	}
}

func TestManagerRelativeConfigAndAbsoluteDiscovery(t *testing.T) {
	m := Manifest{Name: "shop", ConfigCenter: &ConfigCenter{Backend: "shared", KeyPrefix: "config"},
		Registry: &Registry{GRPC: &RegistryBinding{Backend: "shared", Prefix: "grpc"}}}
	envs := managerEnvironments(m, "shared")
	if len(envs) != 2 || envs[0]["key_prefix"]+envs[0]["grpc_prefix"] != "/grpc/" || envs[1]["key_prefix"]+envs[1]["config_prefix"] != "config/" {
		t.Fatalf("prefixes changed: %v", envs)
	}
}

func TestManagerRequiresExistingInitializedDatabase(t *testing.T) {
	err := initializeManager(t.Context(), t.TempDir(), "", Manifest{}, &clusterRecord{Alias: "shared", ManagerInitialized: true})
	if err == nil || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("missing database: %v", err)
	}
}
