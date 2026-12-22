package check

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckDDDDetectsLayerViolations(t *testing.T) {
	dir := t.TempDir()
	const mod = "example.com/team/order"

	// Valid imports across layers.
	writeFile(t, filepath.Join(dir, "internal/domain/order/model/order.go"), `package model
import "context"
var _ context.Context
`)
	writeFile(t, filepath.Join(dir, "internal/application/order/service/order.go"), `package service
import "`+mod+`/internal/domain/order/model"
`)
	writeFile(t, filepath.Join(dir, "internal/interfaces/http/handler/order/order.go"), `package order
import "`+mod+`/internal/application/order/service"
`)

	vs, err := CheckDDD(dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 violations for clean layout, got: %+v", vs)
	}

	// Introduce 3 violations: domain->gin, domain->infrastructure, interfaces->infrastructure/persistence.
	writeFile(t, filepath.Join(dir, "internal/domain/order/service/bad.go"), `package service
import (
	"github.com/gin-gonic/gin"
	"`+mod+`/internal/infrastructure/persistence/repository/order"
)
`)
	writeFile(t, filepath.Join(dir, "internal/interfaces/http/handler/order/bad.go"), `package order
import "`+mod+`/internal/infrastructure/persistence/repository/order"
`)
	// Test files must be ignored.
	writeFile(t, filepath.Join(dir, "internal/domain/order/service/bad_test.go"), `package service
import "gorm.io/gorm"
`)

	vs, err = CheckDDD(dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 3 {
		t.Fatalf("expected 3 violations, got %d: %+v", len(vs), vs)
	}
}

func TestCheckWorkspaceDetectsDepDriftAndSkillStatus(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := stack.Init(base, stack.Manifest{SchemaVersion: stack.CurrentSchemaVersion, Name: "ws"}); err != nil {
		t.Fatal(err)
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	mkSvc := func(alias, cfgVer string) {
		t.Helper()
		dir := filepath.Join(root, alias)
		p, err := scaffold.NewProject(pack, alias, "example.com/ws/"+alias, []string{"http"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
		writeFile(t, filepath.Join(dir, "configs/config.yaml"), "app:\n  name: "+alias+"\nserver:\n  http:\n    enabled: true\n    port: 8080\n")
		writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/ws/"+alias+"\n\ngo 1.26.11\n\nrequire github.com/goairix/config "+cfgVer+"\n")
		if err := stack.AddService(t.Context(), root, alias, alias, false); err != nil {
			t.Fatal(err)
		}
	}
	mkSvc("alpha", "v0.1.0")
	mkSvc("beta", "v0.2.0")

	report, err := CheckWorkspace(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Services) != 2 || !report.OK() {
		t.Fatalf("unexpected workspace report: %+v", report)
	}
	if len(report.DepDrifts) != 1 || report.DepDrifts[0].Module != "github.com/goairix/config" {
		t.Fatalf("expected dependency drift on github.com/goairix/config, got %+v", report.DepDrifts)
	}
}

func TestCheckDDDStagedInspectsStagedBlobsOnly(t *testing.T) {
	dir := t.TempDir()
	const mod = "example.com/team/order"
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	// Unstaged violation should NOT be reported by CheckDDDStaged.
	writeFile(t, filepath.Join(dir, "internal/domain/order/service/unstaged.go"), "package service\nimport \"gorm.io/gorm\"\n")
	// Stage a clean file first.
	good := filepath.Join(dir, "internal/domain/order/model/order.go")
	writeFile(t, good, "package model\nimport \"context\"\nvar _ context.Context\n")
	git("add", "internal/domain/order/model/order.go")

	vs, err := CheckDDDStaged(t.Context(), dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 staged violations, got %+v", vs)
	}

	// Stage a violation, then overwrite the working tree with clean code; staged blob must still fail!
	bad := filepath.Join(dir, "internal/domain/order/service/bad.go")
	writeFile(t, bad, "package service\nimport \"github.com/gin-gonic/gin\"\n")
	git("add", "internal/domain/order/service/bad.go")
	writeFile(t, bad, "package service\n")

	vs, err = CheckDDDStaged(t.Context(), dir, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].Import != "github.com/gin-gonic/gin" {
		t.Fatalf("expected 1 staged gin violation, got %+v", vs)
	}
}

func TestInspectGoModHygiene(t *testing.T) {
	dir := t.TempDir()
	modPath := filepath.Join(dir, "go.mod")

	// Intra-repo ./api replace and own v0.0.0 require are ALLOWED.
	ownMod := `module github.com/goairix/agent/passport

go 1.26.11

replace github.com/goairix/agent/passport/api => ./api

require github.com/goairix/agent/passport/api v0.0.0
`
	writeFile(t, modPath, ownMod)
	reps, phs := inspectGoModHygiene(modPath, "github.com/goairix/agent/passport")
	if len(reps) != 0 || len(phs) != 0 {
		t.Fatalf("intra-repo ./api replace must be allowed, got reps=%v phs=%v", reps, phs)
	}

	// Cross-repo ../ replace is an ERROR; external /api v0.0.0 is a WARNING.
	badMod := `module github.com/goairix/agent/chat

go 1.26.11

replace github.com/goairix/agent/passport/api => ../passport/api

require github.com/goairix/agent/passport/api v0.0.0
`
	writeFile(t, modPath, badMod)
	reps, phs = inspectGoModHygiene(modPath, "github.com/goairix/agent/chat")
	if len(reps) != 1 || !strings.Contains(reps[0], "../passport/api") {
		t.Fatalf("expected 1 cross-repo replace violation, got %v", reps)
	}
	if len(phs) != 1 || phs[0] != "github.com/goairix/agent/passport/api@v0.0.0" {
		t.Fatalf("expected 1 external v0.0.0 placeholder warning, got %v", phs)
	}

	// Verify CheckServiceStaged reads the staged :go.mod blob, not the working tree.
	writeFile(t, filepath.Join(dir, ".goairix.yaml"), "schema_version: 1\ncli_version: v0.12.0\nname: chat\nmodule: github.com/goairix/agent/chat\ncomponents:\n  - http\ntemplate:\n  version: v0.12.0\n  sha256: "+strings.Repeat("a", 64)+"\n  app_commit: "+strings.Repeat("b", 40)+"\n")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "go.mod")
	// Overwrite working tree go.mod with a clean file; staged blob must still fail!
	writeFile(t, modPath, "module github.com/goairix/agent/chat\n\ngo 1.26.11\n")
	rep, err := CheckServiceStaged(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK() || len(rep.LocalReplaceViolations) != 1 {
		t.Fatalf("expected staged go.mod replace violation to fail CheckServiceStaged, got %+v", rep)
	}
}

func TestDoctorAndReportFormatters(t *testing.T) {
	rep := RunDoctor(t.Context(), t.TempDir())
	if len(rep.Tools) < 6 {
		t.Fatalf("expected at least 6 doctor tool checks, got %d", len(rep.Tools))
	}
	var jsonBuf bytes.Buffer
	if err := WriteDoctor(rep, true, locale.English, &jsonBuf); err != nil {
		t.Fatal(err)
	}
	var decoded DoctorReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid doctor JSON: %v\n%s", err, jsonBuf.String())
	}
	if len(decoded.Tools) != len(rep.Tools) {
		t.Fatalf("decoded tools count = %d, want %d", len(decoded.Tools), len(rep.Tools))
	}
	var textBuf bytes.Buffer
	if err := WriteDoctor(rep, false, locale.Chinese, &textBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textBuf.String(), "Goairix 本地开发环境检查") {
		t.Fatalf("unexpected Chinese doctor text:\n%s", textBuf.String())
	}

	// Test ServiceReport & WorkspaceReport formatters (text + JSON + staged + violations).
	sr := ServiceReport{
		Alias:                  "order",
		Name:                   "order",
		Path:                   "/tmp/order",
		Module:                 "example.com/team/order",
		TemplateVersion:        "v0.12.0",
		LatestTemplate:         "v0.13.0",
		TemplateUpToDate:       false,
		SkillStatus:            "outdated",
		HooksConfigured:        true,
		GolangciPresent:        true,
		DDDViolations:          []Violation{{File: "internal/domain/order/bad.go", Line: 3, Layer: "domain", Import: "github.com/gin-gonic/gin", Rule: "domain must not depend on HTTP"}},
		LocalReplaceViolations: []string{"example.com/team/user/api => ../user/api"},
		PlaceholderDeps:        []string{"example.com/team/user/api@v0.0.0"},
	}
	var srText bytes.Buffer
	if err := WriteServiceReport(sr, false, locale.Chinese, &srText); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"落后", "DDD 分层违规", "跨仓库本地 replace", "开发占位依赖"} {
		if !strings.Contains(srText.String(), want) {
			t.Fatalf("ServiceReport text missing %q:\n%s", want, srText.String())
		}
	}
	sr.StagedOnly = true
	srText.Reset()
	if err := WriteServiceReport(sr, false, locale.English, &srText); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(srText.String(), "Forbidden cross-repo local replace") || !strings.Contains(srText.String(), "unreleased v0.0.0") {
		t.Fatalf("unexpected staged report text:\n%s", srText.String())
	}

	ws := WorkspaceReport{
		Workspace: "shop",
		Services:  []ServiceReport{sr},
		DepDrifts: []DepDrift{{Module: "github.com/goairix/config", Versions: map[string]string{"order": "v0.1.0", "user": "v0.2.0"}}},
	}
	var wsText, wsJSON bytes.Buffer
	if err := WriteWorkspaceReport(ws, false, locale.English, &wsText); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wsText.String(), "Cross-service goairix/* dependency drift") {
		t.Fatalf("unexpected workspace text:\n%s", wsText.String())
	}
	if err := WriteWorkspaceReport(ws, true, locale.English, &wsJSON); err != nil {
		t.Fatal(err)
	}
	var decodedWS WorkspaceReport
	if err := json.Unmarshal(wsJSON.Bytes(), &decodedWS); err != nil || decodedWS.Workspace != "shop" {
		t.Fatalf("invalid workspace JSON: %v\n%s", err, wsJSON.String())
	}
}

func TestDoctorGoToolBuildVersionCheckAndBadges(t *testing.T) {
	oldTool := ToolCheck{Name: "shadow", Path: "/usr/local/bin/shadow", OK: true}
	checkGoToolBuildVersion(&oldTool, "go1.25.6", minGoVersion, "GOTOOLCHAIN=go1.26.11 go install example/shadow@latest", "will block git pre-commit hook")
	if oldTool.OK {
		t.Fatalf("expected Go 1.25 built tool to be flagged not OK: %+v", oldTool)
	}
	if !strings.Contains(oldTool.Hint, "go1.25.6") || !strings.Contains(oldTool.Hint, "will block git pre-commit hook") {
		t.Fatalf("unexpected hint: %+v", oldTool)
	}

	newTool := ToolCheck{Name: "shadow", Path: "/usr/local/bin/shadow", OK: true}
	checkGoToolBuildVersion(&newTool, "go1.26.11", minGoVersion, "unused", "unused")
	if !newTool.OK || newTool.Version != "built with go1.26.11" {
		t.Fatalf("expected Go 1.26 built tool to remain OK: %+v", newTool)
	}

	// Workspace targeting Go 1.27 must flag a Go 1.26 built analyzer.
	wsTool := ToolCheck{Name: "golangci-lint", Path: "/usr/local/bin/golangci-lint", OK: true}
	checkGoToolBuildVersion(&wsTool, "go1.26.11", "go1.27.0", "GOTOOLCHAIN=go1.27.0 go install example/lint@latest", "")
	if wsTool.OK || !strings.Contains(wsTool.Hint, "go1.27") {
		t.Fatalf("expected Go 1.26 tool to be flagged for go1.27.0 workspace: %+v", wsTool)
	}

	var out bytes.Buffer
	rep := DoctorReport{
		OK: true,
		Tools: []ToolCheck{
			{Name: "go", Required: true, OK: true, Version: "go1.26.11"},
			oldTool,
			{Name: "buf", Required: false, OK: false, Hint: "only needed for gRPC"},
		},
	}
	if err := WriteDoctor(rep, false, locale.English, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "[WARN    ] shadow") {
		t.Fatalf("expected WARN badge for outdated installed tool:\n%s", text)
	}
	if !strings.Contains(text, "[OPTIONAL] buf") {
		t.Fatalf("expected OPTIONAL badge for missing optional tool:\n%s", text)
	}
}

func TestInspectSkillStatusDetectsMissingAndOutdatedReferences(t *testing.T) {
	dir := t.TempDir()
	if got := inspectSkillStatus(dir); got != "missing" {
		t.Fatalf("empty dir skill_status = %q, want missing", got)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := scaffold.InstallSkill(root); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillStatus(dir); got != "ok" {
		t.Fatalf("freshly installed skill_status = %q, want ok", got)
	}
	refPath := filepath.Join(dir, filepath.FromSlash(scaffold.SkillDir), "references", "commands.md")
	if err := os.Remove(refPath); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillStatus(dir); got != "outdated" {
		t.Fatalf("missing reference skill_status = %q, want outdated", got)
	}
	if err := scaffold.InstallSkillWithOptions(root, true); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillStatus(dir); got != "ok" {
		t.Fatalf("updated skill_status = %q, want ok", got)
	}
}
