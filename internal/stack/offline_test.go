package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanOfflineInputs(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "stack")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	service := filepath.Join(base, "order")
	serviceFixture(t, service, "order", "example.com/order")
	m := Manifest{SchemaVersion: 1, Name: "dev", Services: map[string]Service{"order": {Path: service}}, Backends: map[string]Backend{"dev": {Mode: "managed", Driver: "etcd", Members: 1}}, Gateway: &Gateway{Mode: "managed", Listen: "127.0.0.1:8123", Discovery: "static", ConfigFrom: ConfigFrom{Type: "etcd", Backend: "dev", Key: "/test/gateway"}}}
	t.Setenv("PATH", t.TempDir())
	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"etcd-dev-1", "127.0.0.1:8123", "/test/gateway", "goairix.stack.lock"} {
		if !strings.Contains(plan.String(), want) {
			t.Errorf("plan missing %q: %s", want, plan.String())
		}
	}
	fail := func(want string) {
		t.Helper()
		if _, err := BuildPlan(root, m); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected %s error, got %v", want, err)
		}
	}
	m.Services["etcd-dev-1"] = m.Services["order"]
	delete(m.Services, "order")
	fail("etcd-dev-1")
	delete(m.Services, "etcd-dev-1")
	m.Services["order"] = Service{Path: service, HTTP: &HTTPBinding{Publish: "0.0.0.0:8123"}}
	fail("8123")
	m.Services["order"] = Service{Path: service, Build: &Build{Dockerfile: "custom.Dockerfile"}}
	fail("custom.Dockerfile")
	writeTestFile(t, filepath.Join(service, "custom.Dockerfile"), "ARG PRIVATE_BASE\nFROM ${PRIVATE_BASE}\n")
	fail("PRIVATE_BASE")
	writeTestFile(t, filepath.Join(service, "custom.Dockerfile"), "# empty\n")
	fail("no FROM")
	writeTestFile(t, filepath.Join(service, "custom.Dockerfile"), "FROM scratch\n")
	plan, err = BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.String(), "PRIVATE_BASE") {
		t.Fatal(plan.String())
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("plan wrote into stack directory: %v %v", entries, err)
	}

	lock := filepath.Join(root, "goairix.stack.lock")
	writeTestFile(t, lock, "version: 1\nserviceRecipeSHA256: wrong\n")
	fail("goairix.stack.lock")
	writeTestFile(t, lock, "version: 1\nserviceRecipeSHA256: "+digest(serviceRecipe)+"\nbuilder: busybox@sha256:"+strings.Repeat("1", 64)+"\n")
	fail("builder")
	writeTestFile(t, lock, "version: 1\nserviceRecipeSHA256: "+digest(serviceRecipe)+"\nbuilder: golang@sha256:"+strings.Repeat("1", 64)+"\n")
	if _, err := BuildPlan(root, m); err != nil {
		t.Fatal(err)
	}
	modPath := filepath.Join(service, "go.mod")
	mod, err := os.ReadFile(modPath)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, modPath, string(mod)+"\nreplace example.org/private => ../unavailable\n")
	fail("replace")
}

func TestPlanPublishedAddressRanges(t *testing.T) {
	for _, tc := range []struct {
		a, b     string
		conflict bool
	}{
		{"127.0.0.1:8123", "127.0.0.1:8123", true},
		{"127.0.0.1:8123", "[::ffff:127.0.0.1]:8123", true},
		{":8123", "[::1]:8123", true},
		{"[::]:8123", "[::1]:8123", true},
		{"127.0.0.1:8123", "127.0.0.2:8123", false},
		{"127.0.0.1:8123", "[::1]:8123", false},
		{"0.0.0.0:8123", "127.0.0.1:8124", false},
	} {
		m := Manifest{Services: map[string]Service{"a": {HTTP: &HTTPBinding{Publish: tc.a}}, "b": {HTTP: &HTTPBinding{Publish: tc.b}}}}
		err := checkPlanPorts(m)
		if (err != nil) != tc.conflict || err != nil && (!strings.Contains(err.Error(), "services.a") || !strings.Contains(err.Error(), "services.b")) {
			t.Errorf("ports %s and %s: %v", tc.a, tc.b, err)
		}
	}
}

func TestPlanComposeNamespaceCollision(t *testing.T) {
	m := Manifest{Gateway: &Gateway{Mode: "external", Discovery: "registry"}, Services: map[string]Service{"order": {HTTP: &HTTPBinding{Route: &Route{Prefix: "/order"}}}, "ns-order": {}}}
	if _, err := planComposeServices(m); err == nil || !strings.Contains(err.Error(), "ns-order") {
		t.Fatalf("namespace conflict: %v", err)
	}
}
