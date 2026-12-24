package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/check"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func createUnadoptedServiceFixture(t *testing.T, dir, name, mod string) {
	t.Helper()
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module "+mod+"\n\ngo 1.25.0\n")
	write("main.go", "package main\nfunc main() {}\n")
	write("configs/config.yaml", `config_center:
  type: static
app:
  name: `+name+`
server:
  http:
    enabled: true
    host: 0.0.0.0
    port: 8080
  health:
    enabled: true
    port: 5000
gateway:
  enabled: false
  type: etcd
database:
  driver: postgres
`)
	write("internal/infrastructure/config/loader.go", "package config\nconst cc = \"CONFIG_CENTER_TYPE\"\n")
	write("internal/domain/item/model.go", "package item\ntype Item struct{ ID string }\n")
	write("internal/application/item/service.go", "package item\ntype Service struct{}\n")
	write("internal/interfaces/http/handler.go", "package http\ntype Handler struct{}\n")
}

func TestCLIAdoptCheckContextAndWorkspaceUpgrade(t *testing.T) {
	wsDir, _, _ := setupContractWorkspace(t)
	legacyDir := filepath.Join(wsDir, "legacy")
	createUnadoptedServiceFixture(t, legacyDir, "legacy", "example.com/shop/legacy")

	// 1. Dry-run adopt must not write .goairix.yaml.
	var dryOut bytes.Buffer
	if err := Run(t.Context(), legacyDir, []string{"adopt", "--dry-run", "--json"}, nil, &dryOut, false); err != nil {
		t.Fatalf("adopt --dry-run --json failed: %v\n%s", err, dryOut.String())
	}
	if _, err := os.Stat(filepath.Join(legacyDir, ".goairix.yaml")); !os.IsNotExist(err) {
		t.Fatalf("adopt --dry-run must not write .goairix.yaml")
	}
	var dryRep scaffold.AdoptReport
	if err := json.Unmarshal(dryOut.Bytes(), &dryRep); err != nil {
		t.Fatalf("invalid adopt dry-run JSON: %v\n%s", err, dryOut.String())
	}
	if !dryRep.DryRun || dryRep.Mode != scaffold.ModeAdopted || dryRep.Name != "legacy" {
		t.Fatalf("unexpected adopt dry-run report: %+v", dryRep)
	}

	// 2. Apply adopt and verify check --json and context --json work cleanly without template-behind warnings.
	var out bytes.Buffer
	if err := Run(t.Context(), legacyDir, []string{"adopt", "--json"}, nil, &out, false); err != nil {
		t.Fatalf("adopt --json failed: %v\n%s", err, out.String())
	}
	var chkOut bytes.Buffer
	if err := Run(t.Context(), legacyDir, []string{"check", "--json"}, nil, &chkOut, false); err != nil {
		t.Fatalf("check --json on adopted service failed: %v\n%s", err, chkOut.String())
	}
	var chkRep check.ServiceReport
	if err := json.Unmarshal(chkOut.Bytes(), &chkRep); err != nil {
		t.Fatal(err)
	}
	if chkRep.Mode != scaffold.ModeAdopted || chkRep.TemplateVersion != scaffold.ModeAdopted || !chkRep.TemplateUpToDate {
		t.Fatalf("unexpected adopted check report: %+v", chkRep)
	}

	var ctxOut bytes.Buffer
	if err := Run(t.Context(), legacyDir, []string{"context", "--json"}, nil, &ctxOut, false); err != nil {
		t.Fatalf("context --json on adopted service failed: %v\n%s", err, ctxOut.String())
	}
	if strings.Contains(ctxOut.String(), "goairix upgrade") {
		t.Fatalf("adopted service context must not nag about goairix upgrade:\n%s", ctxOut.String())
	}

	// 3. Attach adopted service into the existing workspace alongside managed services.
	var addOut bytes.Buffer
	if err := Run(t.Context(), wsDir, []string{"stack", "service", "add", "./legacy"}, nil, &addOut, false); err != nil {
		t.Fatalf("stack service add ./legacy failed: %v\n%s", err, addOut.String())
	}

	// 4. stack upgrade --dry-run must gracefully skip adopted service while handling managed services.
	var upgOut bytes.Buffer
	if err := Run(t.Context(), wsDir, []string{"stack", "upgrade", "--dry-run"}, nil, &upgOut, false); err != nil {
		t.Fatalf("stack upgrade --dry-run failed on mixed managed+adopted workspace: %v\n%s", err, upgOut.String())
	}
	if !strings.Contains(upgOut.String(), "legacy: skipped (adopted service, no template lock)") {
		t.Fatalf("expected adopted service skip notice in stack upgrade:\n%s", upgOut.String())
	}

	// 5. stack check --json succeeds on mixed workspace.
	var wsChkOut bytes.Buffer
	if err := Run(t.Context(), wsDir, []string{"stack", "check", "--json"}, nil, &wsChkOut, false); err != nil {
		t.Fatalf("stack check --json failed on mixed workspace: %v\n%s", err, wsChkOut.String())
	}
	var wsRep check.WorkspaceReport
	if err := json.Unmarshal(wsChkOut.Bytes(), &wsRep); err != nil {
		t.Fatal(err)
	}
	if len(wsRep.Services) != 3 {
		t.Fatalf("expected 3 services in mixed workspace check, got %d", len(wsRep.Services))
	}
	if _, err := stack.Load(wsDir); err != nil {
		t.Fatal(err)
	}
}
