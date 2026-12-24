package scaffold

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeAdoptFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanAndApplyAdoptMedworkStyleService(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ai-service")
	writeAdoptFixtureFile(t, filepath.Join(root, "go.mod"), "module hxsyai.com/ai/doctor-platform/ai-service\n\ngo 1.25.0\n")
	writeAdoptFixtureFile(t, filepath.Join(root, "configs", "config.yaml"), `config_center:
  type: static
app:
  name: user
server:
  http:
    enabled: true
    port: 8080
  grpc:
    enabled: true
    port: 3000
  websocket:
    enabled: true
    port: 4000
  health:
    enabled: true
    port: 5000
gateway:
  enabled: false
  type: etcd
database:
  driver: postgres
redis:
  main:
    mode: standalone
message_queue:
  driver: amqp
etcd:
  grpc:
    addr: 127.0.0.1:2379
storage:
  driver: local
monitor:
  enabled: false
`)
	writeAdoptFixtureFile(t, filepath.Join(root, "cmd", "app", "app.go"), "package app\nfunc Execute() {}\n")
	writeAdoptFixtureFile(t, filepath.Join(root, "internal", "infrastructure", "config", "loader.go"), `package config
const envKey = "CONFIG_CENTER_TYPE"
`)
	writeAdoptFixtureFile(t, filepath.Join(root, "internal", "di", "wire.go"), "package di\n")
	for _, layer := range []string{"domain", "application", "infrastructure", "interfaces"} {
		if err := os.MkdirAll(filepath.Join(root, "internal", layer), 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeAdoptFixtureFile(t, filepath.Join(root, "Dockerfile"), "FROM scratch\n")
	writeAdoptFixtureFile(t, filepath.Join(root, ".golangci.yml"), "version: \"2\"\n")

	plan, err := PlanAdopt(root, AdoptOptions{})
	if err != nil {
		t.Fatalf("PlanAdopt failed: %v", err)
	}
	if plan.Project.Name != "ai-service" {
		t.Fatalf("expected inferred name ai-service, got %q", plan.Project.Name)
	}
	if plan.Project.Mode != ModeAdopted || !plan.Project.IsAdopted() {
		t.Fatalf("expected adopted mode, got %q", plan.Project.Mode)
	}
	if plan.Project.Template != (TemplateLock{}) {
		t.Fatalf("expected empty template lock for adopted project, got %+v", plan.Project.Template)
	}
	if strings.Contains(string(plan.Record), "template:") {
		t.Fatalf("adopted .goairix.yaml should omit template block:\n%s", plan.Record)
	}

	wantComps := []string{"config-center", "database", "gateway", "grpc-server", "health", "http", "mq", "observability", "redis", "registry", "storage", "websocket"}
	if !slices.Equal(plan.Project.Components, wantComps) {
		t.Fatalf("components = %v, want %v", plan.Project.Components, wantComps)
	}
	if plan.Report.SupportsConfigFlag {
		t.Fatal("expected SupportsConfigFlag=false")
	}
	if !plan.Report.SupportsConfigEnv || !plan.Report.HasWire || !plan.Report.HasDDDLayout || !plan.Report.HasDockerfile || !plan.Report.HasGolangci {
		t.Fatalf("unexpected capability detection: %+v", plan.Report)
	}
	// Should warn about both app.name mismatch ("user" != "ai-service") and missing -config flag.
	joinedWarnings := strings.Join(plan.Report.Warnings, "\n")
	if !strings.Contains(joinedWarnings, `app.name ("user") differs from project name ("ai-service")`) {
		t.Fatalf("expected app.name mismatch warning, got: %v", plan.Report.Warnings)
	}
	if !strings.Contains(joinedWarnings, "CONFIG_CENTER_TYPE") {
		t.Fatalf("expected -config / CONFIG_CENTER_TYPE guidance warning, got: %v", plan.Report.Warnings)
	}

	// Apply adopt with --skill and verify ReadProject succeeds.
	rep, err := ApplyAdopt(t.Context(), plan, true)
	if err != nil {
		t.Fatalf("ApplyAdopt failed: %v", err)
	}
	if !rep.SkillInstalled {
		t.Fatal("expected SkillInstalled=true")
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(SkillPath))); err != nil {
		t.Fatalf("expected installed skill: %v", err)
	}

	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	loaded, err := ReadProject(r)
	if err != nil {
		t.Fatalf("ReadProject failed on adopted service: %v", err)
	}
	if !loaded.IsAdopted() || loaded.Name != "ai-service" || loaded.Module != "hxsyai.com/ai/doctor-platform/ai-service" {
		t.Fatalf("unexpected loaded adopted project: %+v", loaded)
	}

	// Re-running without --force must fail; with --force must succeed.
	if _, err := PlanAdopt(root, AdoptOptions{}); err == nil {
		t.Fatal("expected PlanAdopt without --force to fail when .goairix.yaml exists")
	}
	if _, err := PlanAdopt(root, AdoptOptions{Force: true}); err != nil {
		t.Fatalf("expected PlanAdopt with --force to refresh adopted record: %v", err)
	}

	// Template-locked operations must cleanly reject adopted projects.
	if _, err := PlanAdd(t.Context(), root, []string{"redis"}); err == nil || !strings.Contains(err.Error(), "adopted") {
		t.Fatalf("expected PlanAdd to reject adopted project, got: %v", err)
	}
	if _, err := PlanUpgrade(t.Context(), root); err == nil || !strings.Contains(err.Error(), "adopted") {
		t.Fatalf("expected PlanUpgrade to reject adopted project, got: %v", err)
	}
	if _, err := PlanModuleWithOptions(t.Context(), root, "billing", ModuleOptions{}); err == nil || !strings.Contains(err.Error(), "adopted") {
		t.Fatalf("expected PlanModuleWithOptions to reject adopted project, got: %v", err)
	}
}

func TestAdoptDetectsConfigCenterFromEnvAndGRPCClientFromEtcd(t *testing.T) {
	root := filepath.Join(t.TempDir(), "relay")
	writeAdoptFixtureFile(t, filepath.Join(root, "go.mod"), "module hxsyai.com/ai/medwork/relay\n\ngo 1.26.0\n")
	writeAdoptFixtureFile(t, filepath.Join(root, "configs", "config.yaml"), `app:
  name: relay
server:
  http:
    enabled: true
    port: 8080
etcd:
  grpc:
    addr: 127.0.0.1:2379
gateway:
  enabled: false
`)
	writeAdoptFixtureFile(t, filepath.Join(root, "internal", "infrastructure", "config", "loader.go"), `package config
const x = "CONFIG_CENTER_TYPE"
`)
	plan, err := PlanAdopt(root, AdoptOptions{})
	if err != nil {
		t.Fatalf("PlanAdopt failed: %v", err)
	}
	for _, want := range []string{"config-center", "gateway", "grpc-client", "http", "registry"} {
		if !plan.Project.Has(want) {
			t.Errorf("expected component %q to be detected, got %v", want, plan.Project.Components)
		}
	}

	// Viper AutomaticEnv + config_center.type (without literal CONFIG_CENTER_TYPE string) must also be detected.
	evRoot := filepath.Join(t.TempDir(), "event-center")
	writeAdoptFixtureFile(t, filepath.Join(evRoot, "go.mod"), "module hxsyai.com/ai/doctor-platform/event-center\n\ngo 1.25.0\n")
	writeAdoptFixtureFile(t, filepath.Join(evRoot, "configs", "config.yaml"), "app:\n  name: event-center\nserver:\n  http:\n    enabled: true\n    port: 8080\n")
	writeAdoptFixtureFile(t, filepath.Join(evRoot, "internal", "infrastructure", "config", "loader.go"), `package config
func load() { v.AutomaticEnv(); _ = v.GetString("config_center.type") }
`)
	evPlan, err := PlanAdopt(evRoot, AdoptOptions{})
	if err != nil {
		t.Fatalf("PlanAdopt(event-center) failed: %v", err)
	}
	if !evPlan.Report.SupportsConfigEnv || !evPlan.Project.Has("config-center") {
		t.Fatalf("expected AutomaticEnv+config_center.type to detect config-center, got %+v", evPlan.Report)
	}
}

func TestAdoptRefusesToOverwriteManagedProjectEvenWithForce(t *testing.T) {
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	proj, err := NewProject(pack, "managed-svc", "example.com/team/managed-svc", []string{"http", "health"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(proj)
	if err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(parent, "managed-svc")
	for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
		writeAdoptFixtureFile(t, filepath.Join(svcDir, f), string(files[f].Data))
	}

	// Managed .goairix.yaml must not contain mode: managed (byte-compatible with existing output).
	if strings.Contains(string(files[".goairix.yaml"].Data), "mode:") {
		t.Fatalf("managed .goairix.yaml should omit mode field:\n%s", files[".goairix.yaml"].Data)
	}

	if _, err := PlanAdopt(svcDir, AdoptOptions{Force: true}); err == nil || !strings.Contains(err.Error(), "managed") {
		t.Fatalf("expected PlanAdopt(--force) to refuse downgrading managed project, got: %v", err)
	}
}

func TestReadProjectRejectsInvalidModeAndEnforcesManagedTemplateLock(t *testing.T) {
	dir := t.TempDir()
	writeAdoptFixtureFile(t, filepath.Join(dir, "go.mod"), "module example.com/team/demo\n\ngo 1.26.11\n")

	// Unknown mode must fail.
	writeAdoptFixtureFile(t, filepath.Join(dir, ".goairix.yaml"), `schema_version: 1
cli_version: v1.3.4
mode: custom
name: demo
module: example.com/team/demo
components:
  - http
`)
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := ReadProject(r); err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("expected unsupported mode error, got: %v", err)
	}

	// Managed project (mode omitted) without template lock must STILL fail.
	writeAdoptFixtureFile(t, filepath.Join(dir, ".goairix.yaml"), `schema_version: 1
cli_version: v1.3.4
name: demo
module: example.com/team/demo
components:
  - http
`)
	if _, err := ReadProject(r); err == nil || !strings.Contains(err.Error(), "missing template.version") {
		t.Fatalf("expected managed project missing template.version error, got: %v", err)
	}
}
