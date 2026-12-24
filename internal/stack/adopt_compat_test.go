package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestGatewayPreserveRoutesAndRouteReferenceExposure(t *testing.T) {
	root := t.TempDir()
	userDir := filepath.Join(root, "user")
	internalDir := filepath.Join(root, "internal-worker")
	gwDir := filepath.Join(root, "gateway")

	writeMinimalService(t, userDir, "user", "example.com/med/user", []string{"http", "gateway", "config-center"})
	writeMinimalService(t, internalDir, "internal-worker", "example.com/med/internal-worker", []string{"http", "gateway", "config-center"})
	writeTestFile(t, filepath.Join(gwDir, "gateway.yaml"), `server:
  listen: ":8080"
auth_schemes:
  app_user:
    type: jwt
routes:
  - name: user-api
    prefix: /api/v1/users
    service: user
    middleware:
      auth:
        scheme: app_user
        mode: required
`)
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: med\n")

	// Case 1: gateway.yaml explicitly references "user" (preserveRoutes=false).
	// "user" should be exposed even without services.user.route; "internal-worker" (unreferenced) must NOT be exposed.
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "med",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Gateway:       &Gateway{Enabled: true, Path: "./gateway", Listen: "127.0.0.1:18080", Discovery: "static"},
		Services: map[string]Service{
			"user":            {Path: "./user", ConfigMode: "etcd"},
			"internal-worker": {Path: "./internal-worker", ConfigMode: "etcd"},
		},
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		t.Fatal(err)
	}
	gwYAML, _, err := SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	gwDoc, err := decodeDocument(gwYAML)
	if err != nil {
		t.Fatal(err)
	}
	if at(gwDoc, "discovery.static.services.user") == nil {
		t.Fatalf("expected referenced service 'user' in static discovery:\n%s", gwYAML)
	}
	if at(gwDoc, "discovery.static.services.internal-worker") != nil {
		t.Fatalf("unreferenced service 'internal-worker' should NOT be exposed when preserveRoutes=false:\n%s", gwYAML)
	}
	if at(gwDoc, "auth_schemes.app_user.type") != "jwt" {
		t.Fatalf("expected gateway.yaml auth_schemes to be preserved:\n%s", gwYAML)
	}

	// Registry mode: "user" gets gateway.enabled=true, "internal-worker" stays gateway.enabled=false.
	plan.Manifest.Gateway.Discovery = "registry"
	byAlias := map[string]ServicePlan{}
	for _, s := range plan.Services {
		byAlias[s.Alias] = s
	}
	userCfg, _, err := SynthesizeServiceConfig(root, plan, byAlias["user"], ports)
	if err != nil {
		t.Fatal(err)
	}
	userDoc, err := decodeDocument(userCfg)
	if err != nil {
		t.Fatal(err)
	}
	if at(userDoc, "gateway.enabled") != true {
		t.Fatalf("expected gateway.enabled=true for gateway.yaml-referenced service:\n%s", userCfg)
	}

	workerCfg, _, err := SynthesizeServiceConfig(root, plan, byAlias["internal-worker"], ports)
	if err != nil {
		t.Fatal(err)
	}
	workerDoc, err := decodeDocument(workerCfg)
	if err != nil {
		t.Fatal(err)
	}
	if at(workerDoc, "gateway.enabled") != false {
		t.Fatalf("expected gateway.enabled=false for unreferenced service when preserveRoutes=false:\n%s", workerCfg)
	}

	// Case 2: preserveRoutes=true exposes ALL HTTP services (with gateway component in registry mode)
	// and skips auto-assigning /api/<alias> during stack service add.
	plan.Manifest.Gateway.PreserveRoutes = true
	workerCfg2, _, err := SynthesizeServiceConfig(root, plan, byAlias["internal-worker"], ports)
	if err != nil {
		t.Fatal(err)
	}
	workerDoc2, err := decodeDocument(workerCfg2)
	if err != nil {
		t.Fatal(err)
	}
	if at(workerDoc2, "gateway.enabled") != true {
		t.Fatalf("expected gateway.enabled=true when gateway.preserveRoutes=true:\n%s", workerCfg2)
	}

	plan.Manifest.Gateway.Discovery = "static"
	gwYAML2, _, err := SynthesizeGatewayConfig(plan, ports)
	if err != nil {
		t.Fatal(err)
	}
	gwDoc2, err := decodeDocument(gwYAML2)
	if err != nil {
		t.Fatal(err)
	}
	if at(gwDoc2, "discovery.static.services.internal-worker") == nil {
		t.Fatalf("expected internal-worker in static discovery when preserveRoutes=true:\n%s", gwYAML2)
	}

	att := ServiceAttachment{
		ServicePlan: byAlias["user"],
		Manifest:    plan.Manifest,
	}
	att.setDefaults(scaffold.Project{Components: []string{"http", "gateway", "config-center"}})
	if att.Binding.Route != nil {
		t.Fatalf("expected nil auto-route when gateway.preserveRoutes=true, got %+v", att.Binding.Route)
	}
}

func TestWorkspaceSharedModulesInGoWork(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "user"), "user", "hxsyai.com/med/user", []string{"http"})
	writeTestFile(t, filepath.Join(root, "proto", "go.mod"), "module hxsyai.com/med/proto\n\ngo 1.25.0\n")
	writeTestFile(t, filepath.Join(root, "pkg", "go.mod"), "module hxsyai.com/med/pkg\n\ngo 1.25.0\n")

	manifest := `schemaVersion: 2
name: medwork
modules:
  - ./proto
  - ./pkg
services:
  user:
    path: ./user
`
	writeTestFile(t, filepath.Join(root, ManifestFile), manifest)

	workPath, dirs, err := SyncWorkspaceGoWork(root)
	if err != nil {
		t.Fatalf("SyncWorkspaceGoWork failed: %v", err)
	}
	for _, want := range []string{"./pkg", "./proto", "./user"} {
		if !slices.Contains(dirs, want) {
			t.Fatalf("expected %q in go.work dirs, got %v", want, dirs)
		}
	}
	raw, err := os.ReadFile(workPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"./pkg", "./proto", "./user"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("go.work missing %q:\n%s", want, raw)
		}
	}

	// Validation rejects empty or duplicate modules entries.
	bad := Manifest{SchemaVersion: CurrentSchemaVersion, Name: "medwork", Modules: []string{"./proto", "proto"}}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected duplicate modules entry to fail Validate")
	}
	empty := Manifest{SchemaVersion: CurrentSchemaVersion, Name: "medwork", Modules: []string{"   "}}
	if err := empty.Validate(); err == nil {
		t.Fatal("expected empty modules entry to fail Validate")
	}
}

func TestGoWorkReconcilesRemoteReplacesAndServiceIsolation(t *testing.T) {
	root := t.TempDir()
	svcA := filepath.Join(root, "svc-a")
	svcB := filepath.Join(root, "svc-b")
	svcIso := filepath.Join(root, "svc-isolated")

	writeMinimalService(t, svcA, "svc-a", "hxsyai.com/med/svc-a", []string{"http"})
	writeMinimalService(t, svcB, "svc-b", "hxsyai.com/med/svc-b", []string{"http"})
	writeMinimalService(t, svcIso, "svc-isolated", "hxsyai.com/med/svc-isolated", []string{"http"})

	writeTestFile(t, filepath.Join(svcA, "go.mod"), `module hxsyai.com/med/svc-a

go 1.25.0

replace hxsyai.com/med/pkg v0.1.20 => gitlab.example.com/med/pkg.git v0.1.20
`)
	writeTestFile(t, filepath.Join(svcB, "go.mod"), `module hxsyai.com/med/svc-b

go 1.25.0

replace hxsyai.com/med/pkg v0.1.21 => gitlab.example.com/med/pkg.git v0.1.21
`)
	writeTestFile(t, filepath.Join(svcIso, "go.mod"), `module hxsyai.com/med/svc-isolated

go 1.25.0

replace hxsyai.com/med/pkg v0.1.18 => gitlab.example.com/med/pkg.git v0.1.18
`)

	writeTestFile(t, filepath.Join(root, ManifestFile), `schemaVersion: 2
name: medwork
services:
  svc-a:
    path: ./svc-a
  svc-b:
    path: ./svc-b
  svc-isolated:
    path: ./svc-isolated
    goWork: false
`)

	workPath, dirs, err := SyncWorkspaceGoWork(root)
	if err != nil {
		t.Fatalf("SyncWorkspaceGoWork failed: %v", err)
	}
	if slices.Contains(dirs, "./svc-isolated") {
		t.Fatalf("svc-isolated (goWork: false) must not be added to go.work: %v", dirs)
	}
	raw, err := os.ReadFile(workPath)
	if err != nil {
		t.Fatal(err)
	}
	wantRep := "replace hxsyai.com/med/pkg => gitlab.example.com/med/pkg.git v0.1.21"
	if !strings.Contains(string(raw), wantRep) {
		t.Fatalf("expected unified highest remote replace %q in go.work:\n%s", wantRep, raw)
	}
	if got := resolveServiceGoWork(svcIso); got != "off" {
		t.Fatalf("resolveServiceGoWork(svc-isolated) = %q, want off", got)
	}
	gotWork, err := canonicalPath(resolveServiceGoWork(svcA))
	if err != nil || gotWork != workPath {
		t.Fatalf("resolveServiceGoWork(svc-a) = %q (%v), want %q", gotWork, err, workPath)
	}
}

func TestLegacyAndModernMinIOCredentialBinding(t *testing.T) {
	root := t.TempDir()
	legacyDir := filepath.Join(root, "file-legacy")
	modernDir := filepath.Join(root, "file-modern")

	// Adopted service with legacy access_key_id / access_key_secret keys.
	writeTestFile(t, filepath.Join(legacyDir, ".goairix.yaml"), `schema_version: 1
cli_version: v1.3.4
mode: adopted
name: file-legacy
module: example.com/med/file-legacy
components:
  - http
  - storage
`)
	writeTestFile(t, filepath.Join(legacyDir, "go.mod"), "module example.com/med/file-legacy\n\ngo 1.25.0\n")
	writeTestFile(t, filepath.Join(legacyDir, "configs", "config.yaml"), `app:
  name: file-legacy
server:
  http:
    enabled: true
    port: 8080
storage:
  driver: minio
  minio:
    endpoint: ""
    access_key_id: ""
    access_key_secret: ""
    bucket: ""
`)

	// Modern service with access_key / access_secret keys.
	writeTestFile(t, filepath.Join(modernDir, ".goairix.yaml"), `schema_version: 1
cli_version: v1.3.4
mode: adopted
name: file-modern
module: example.com/med/file-modern
components:
  - http
  - storage
`)
	writeTestFile(t, filepath.Join(modernDir, "go.mod"), "module example.com/med/file-modern\n\ngo 1.25.0\n")
	writeTestFile(t, filepath.Join(modernDir, "configs", "config.yaml"), `app:
  name: file-modern
server:
  http:
    enabled: true
    port: 8080
storage:
  driver: minio
  minio:
    endpoint: ""
    access_key: ""
    access_secret: ""
    bucket: ""
`)
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: med\n")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "med",
		Infra:         &Infra{MinIO: &MinIOInfra{Enabled: true, Port: 19000, AccessKey: "ak", SecretKey: "sk"}},
		Services: map[string]Service{
			"file-legacy": {Path: "./file-legacy"},
			"file-modern": {Path: "./file-modern"},
		},
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		t.Fatal(err)
	}
	byAlias := map[string]ServicePlan{}
	for _, s := range plan.Services {
		byAlias[s.Alias] = s
	}

	legacyYAML, _, err := SynthesizeServiceConfig(root, plan, byAlias["file-legacy"], ports)
	if err != nil {
		t.Fatal(err)
	}
	legacyDoc, err := decodeDocument(legacyYAML)
	if err != nil {
		t.Fatal(err)
	}
	if at(legacyDoc, "storage.minio.access_key_id") != "ak" || at(legacyDoc, "storage.minio.access_key_secret") != "sk" {
		t.Fatalf("expected legacy MinIO keys populated:\n%s", legacyYAML)
	}
	if at(legacyDoc, "storage.minio.access_key") != nil || at(legacyDoc, "storage.minio.access_secret") != nil {
		t.Fatalf("legacy MinIO config should not be polluted with new keys:\n%s", legacyYAML)
	}

	modernYAML, _, err := SynthesizeServiceConfig(root, plan, byAlias["file-modern"], ports)
	if err != nil {
		t.Fatal(err)
	}
	modernDoc, err := decodeDocument(modernYAML)
	if err != nil {
		t.Fatal(err)
	}
	if at(modernDoc, "storage.minio.access_key") != "ak" || at(modernDoc, "storage.minio.access_secret") != "sk" {
		t.Fatalf("expected modern MinIO keys populated:\n%s", modernYAML)
	}
	if at(modernDoc, "storage.minio.access_key_id") != nil || at(modernDoc, "storage.minio.access_key_secret") != nil {
		t.Fatalf("modern MinIO config should not be polluted with legacy keys:\n%s", modernYAML)
	}
}
