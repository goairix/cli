package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
	"github.com/goairix/cli/skills"
)

// ServiceReport summarizes architecture compliance and template/governance freshness for one service.
type ServiceReport struct {
	Alias                  string            `json:"alias,omitempty"`
	Name                   string            `json:"name"`
	Path                   string            `json:"path"`
	Module                 string            `json:"module"`
	Mode                   string            `json:"mode,omitempty"`
	TemplateVersion        string            `json:"template_version"`
	LatestTemplate         string            `json:"latest_template"`
	TemplateUpToDate       bool              `json:"template_up_to_date"`
	StagedOnly             bool              `json:"staged_only,omitempty"`
	SkillStatus            string            `json:"skill_status,omitempty"` // ok | outdated | missing
	HooksConfigured        bool              `json:"hooks_configured,omitempty"`
	GolangciPresent        bool              `json:"golangci_present,omitempty"`
	GoairixDeps            map[string]string `json:"goairix_deps,omitempty"`
	DDDViolations          []Violation       `json:"ddd_violations,omitempty"`
	LocalReplaceViolations []string          `json:"local_replace_violations,omitempty"`
	PlaceholderDeps        []string          `json:"placeholder_deps,omitempty"`
}

// OK reports whether the service has zero DDD or forbidden go.mod local-replace violations.
func (r ServiceReport) OK() bool {
	return len(r.DDDViolations) == 0 && len(r.LocalReplaceViolations) == 0
}

// DepDrift highlights a github.com/goairix/* module that has divergent versions across services in a workspace.
type DepDrift struct {
	Module   string            `json:"module"`
	Versions map[string]string `json:"versions"` // service alias -> version
}

// WorkspaceReport aggregates ServiceReport across all services in a workspace plus dependency drift.
type WorkspaceReport struct {
	Workspace              string                                 `json:"workspace"`
	Services               []ServiceReport                        `json:"services"`
	DepDrifts              []DepDrift                             `json:"dep_drifts,omitempty"`
	SharedDatabaseWarnings []stack.SharedDatabaseMigrationWarning `json:"shared_database_warnings,omitempty"`
}

// OK reports whether every service in the workspace passed DDD boundary checks.
func (r WorkspaceReport) OK() bool {
	for _, s := range r.Services {
		if !s.OK() {
			return false
		}
	}
	return true
}

// CheckService runs DDD import boundary checks and governance/template freshness checks on serviceDir.
func CheckService(ctx context.Context, serviceDir string) (ServiceReport, error) {
	abs, err := filepath.Abs(serviceDir)
	if err != nil {
		return ServiceReport{}, err
	}
	rootFS, err := os.OpenRoot(abs)
	if err != nil {
		return ServiceReport{}, err
	}
	p, err := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()
	if err != nil {
		return ServiceReport{}, err
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return ServiceReport{}, err
	}
	violations, err := CheckDDD(abs, p.Module)
	if err != nil {
		return ServiceReport{}, err
	}
	deps := readGoairixDeps(filepath.Join(abs, "go.mod"), p.Module)
	localReplaces, placeholders := inspectGoModHygiene(filepath.Join(abs, "go.mod"), p.Module)
	skillStatus := inspectSkillStatus(abs)
	hooksOK := inspectHooksConfigured(ctx, abs)
	_, lintErr := os.Stat(filepath.Join(abs, ".golangci.yml"))

	mode := ""
	tmplVer := p.Template.Version
	tmplUpToDate := p.Template.SHA256 == pack.Lock.SHA256
	if p.IsAdopted() {
		mode = scaffold.ModeAdopted
		tmplVer = scaffold.ModeAdopted
		tmplUpToDate = true
	}

	return ServiceReport{
		Name:                   p.Name,
		Path:                   abs,
		Module:                 p.Module,
		Mode:                   mode,
		TemplateVersion:        tmplVer,
		LatestTemplate:         pack.Lock.Version,
		TemplateUpToDate:       tmplUpToDate,
		SkillStatus:            skillStatus,
		HooksConfigured:        hooksOK,
		GolangciPresent:        lintErr == nil,
		GoairixDeps:            deps,
		DDDViolations:          violations,
		LocalReplaceViolations: localReplaces,
		PlaceholderDeps:        placeholders,
	}, nil
}

// CheckServiceStaged runs a fast DDD import boundary check on Git-staged Go files only (for pre-commit hooks).
func CheckServiceStaged(ctx context.Context, serviceDir string) (ServiceReport, error) {
	abs, err := filepath.Abs(serviceDir)
	if err != nil {
		return ServiceReport{}, err
	}
	rootFS, err := os.OpenRoot(abs)
	if err != nil {
		return ServiceReport{}, err
	}
	p, err := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()
	if err != nil {
		return ServiceReport{}, err
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return ServiceReport{}, err
	}
	violations, err := CheckDDDStaged(ctx, abs, p.Module)
	if err != nil {
		return ServiceReport{}, err
	}
	var localReplaces, placeholders []string
	if stagedMod, ok := readStagedFile(ctx, abs, "go.mod"); ok {
		localReplaces, placeholders = inspectGoModBytes(stagedMod, filepath.Join(abs, "go.mod"), p.Module)
	}
	mode := ""
	tmplVer := p.Template.Version
	tmplUpToDate := p.Template.Version == pack.Lock.Version && p.Template.SHA256 == pack.Lock.SHA256
	if p.IsAdopted() {
		mode = scaffold.ModeAdopted
		tmplVer = scaffold.ModeAdopted
		tmplUpToDate = true
	}
	return ServiceReport{
		Name:                   p.Name,
		Path:                   abs,
		Module:                 p.Module,
		Mode:                   mode,
		TemplateVersion:        tmplVer,
		LatestTemplate:         pack.Lock.Version,
		TemplateUpToDate:       tmplUpToDate,
		StagedOnly:             true,
		DDDViolations:          violations,
		LocalReplaceViolations: localReplaces,
		PlaceholderDeps:        placeholders,
	}, nil
}

// CheckWorkspace inspects all checked-out services in goairix.stack.yaml and computes cross-service dependency drift.
func CheckWorkspace(ctx context.Context, root string) (WorkspaceReport, error) {
	m, err := stack.Load(root)
	if err != nil {
		return WorkspaceReport{}, err
	}
	plan, err := stack.PreviewPlan(root, m)
	if err != nil {
		return WorkspaceReport{}, err
	}
	report := WorkspaceReport{
		Workspace: m.Name,
		Services:  make([]ServiceReport, 0, len(plan.Services)),
	}
	depMatrix := map[string]map[string]string{}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		sr, err := CheckService(ctx, s.Path)
		if err != nil {
			return WorkspaceReport{}, fmt.Errorf("services.%s: %w", s.Alias, err)
		}
		sr.Alias = s.Alias
		report.Services = append(report.Services, sr)
		for mod, ver := range sr.GoairixDeps {
			if depMatrix[mod] == nil {
				depMatrix[mod] = map[string]string{}
			}
			depMatrix[mod][s.Alias] = ver
		}
	}
	var mods []string
	for mod := range depMatrix {
		mods = append(mods, mod)
	}
	slices.Sort(mods)
	for _, mod := range mods {
		versions := map[string]bool{}
		for _, v := range depMatrix[mod] {
			versions[v] = true
		}
		if len(versions) > 1 {
			report.DepDrifts = append(report.DepDrifts, DepDrift{
				Module:   mod,
				Versions: depMatrix[mod],
			})
		}
	}
	report.SharedDatabaseWarnings = stack.SharedDatabaseMigrationWarnings(root, plan.Services)
	return report, nil
}

// WriteServiceReport formats ServiceReport as human text or JSON.
func WriteServiceReport(r ServiceReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if r.StagedOnly {
		if r.OK() {
			if _, err := fmt.Fprintf(out, lang.Text("Staged check (%s): OK\n", "暂存区检查（%s）：通过\n"), r.Name); err != nil {
				return err
			}
		} else {
			if len(r.DDDViolations) > 0 {
				if _, err := fmt.Fprintf(out, lang.Text("Staged DDD violations in %s (%d):\n", "暂存区 DDD 分层违规（%s，共 %d 处）：\n"), r.Name, len(r.DDDViolations)); err != nil {
					return err
				}
				for _, v := range r.DDDViolations {
					if _, err := fmt.Fprintf(out, "  - %s:%d [%s] imports %q (%s)\n", v.File, v.Line, v.Layer, v.Import, v.Rule); err != nil {
						return err
					}
				}
			}
			if len(r.LocalReplaceViolations) > 0 {
				if _, err := fmt.Fprintf(out, lang.Text(
					"Forbidden cross-repo local replace in %s/go.mod (use workspace go.work instead):\n",
					"%s/go.mod 中禁止提交跨仓库本地 replace（请改用工作区 go.work）：\n",
				), r.Name); err != nil {
					return err
				}
				for _, rep := range r.LocalReplaceViolations {
					if _, err := fmt.Fprintf(out, "  - %s\n", rep); err != nil {
						return err
					}
				}
			}
		}
		if len(r.PlaceholderDeps) > 0 {
			_, _ = fmt.Fprintf(out, lang.Text(
				"Warning: unreleased v0.0.0 contract placeholder(s) in %s/go.mod (run `goairix proto release` + `goairix stack proto sync` before CI/deploy):\n",
				"警告：%s/go.mod 中存在未发布的 v0.0.0 契约占位依赖（提测/部署前请先执行 `goairix proto release` + `goairix stack proto sync`）：\n",
			), r.Name)
			for _, dep := range r.PlaceholderDeps {
				_, _ = fmt.Fprintf(out, "  - %s\n", dep)
			}
		}
		return nil
	}
	tmplState := lang.Text("up to date", "最新")
	if r.Mode == scaffold.ModeAdopted {
		tmplState = lang.Text("no template lock", "存量纳管，无模板锁")
	} else if !r.TemplateUpToDate {
		tmplState = fmt.Sprintf(lang.Text("outdated (latest %s)", "落后（最新 %s）"), r.LatestTemplate)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Service: %s (%s)\n", "服务：%s（%s）\n"), r.Name, r.Module); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Template: %s [%s]\n  Skill: %s | Hooks: %t | .golangci.yml: %t\n",
		"  模板：%s [%s]\n  AI 技能：%s | Git Hooks：%t | .golangci.yml：%t\n"),
		r.TemplateVersion, tmplState, r.SkillStatus, r.HooksConfigured, r.GolangciPresent); err != nil {
		return err
	}
	if len(r.DDDViolations) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  DDD boundaries: OK", "  DDD 分层检查：通过")); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, lang.Text("  DDD boundary violations (%d):\n", "  DDD 分层违规（%d 处）：\n"), len(r.DDDViolations)); err != nil {
			return err
		}
		for _, v := range r.DDDViolations {
			if _, err := fmt.Fprintf(out, "    - %s:%d [%s] imports %q (%s)\n", v.File, v.Line, v.Layer, v.Import, v.Rule); err != nil {
				return err
			}
		}
	}
	if len(r.LocalReplaceViolations) > 0 {
		if _, err := fmt.Fprintf(out, lang.Text(
			"  go.mod cross-repo local replace violations (%d — remove and use workspace go.work):\n",
			"  go.mod 跨仓库本地 replace 违规（%d 处 — 请移除并改用工作区 go.work）：\n",
		), len(r.LocalReplaceViolations)); err != nil {
			return err
		}
		for _, rep := range r.LocalReplaceViolations {
			if _, err := fmt.Fprintf(out, "    - %s\n", rep); err != nil {
				return err
			}
		}
	}
	if len(r.PlaceholderDeps) > 0 {
		if _, err := fmt.Fprint(out, lang.Text(
			"  go.mod dev placeholders (warn — release contract with `goairix proto release` before CI):\n",
			"  go.mod 开发占位依赖（警告 — CI/发版前请先执行 `goairix proto release` + `goairix stack proto sync`）：\n",
		)); err != nil {
			return err
		}
		for _, dep := range r.PlaceholderDeps {
			if _, err := fmt.Fprintf(out, "    - %s\n", dep); err != nil {
				return err
			}
		}
	}
	return nil
}

// WriteWorkspaceReport formats WorkspaceReport as human text or JSON.
func WriteWorkspaceReport(r WorkspaceReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Workspace check: %s (%d services)\n", "工作区巡检：%s（共 %d 个服务）\n"), r.Workspace, len(r.Services)); err != nil {
		return err
	}
	for _, s := range r.Services {
		ddd := "OK"
		if len(s.DDDViolations) > 0 {
			ddd = fmt.Sprintf("%d violation(s)", len(s.DDDViolations))
		}
		tmpl := s.TemplateVersion
		if s.Mode == scaffold.ModeAdopted {
			tmpl = scaffold.ModeAdopted
		} else if !s.TemplateUpToDate {
			tmpl += " -> " + s.LatestTemplate
		}
		if _, err := fmt.Fprintf(out, "  - %-14s template=%-16s skill=%-8s hooks=%-5t ddd=%s\n",
			s.Alias, tmpl, s.SkillStatus, s.HooksConfigured, ddd); err != nil {
			return err
		}
		for _, v := range s.DDDViolations {
			if _, err := fmt.Fprintf(out, "      ! %s:%d [%s] imports %q (%s)\n", v.File, v.Line, v.Layer, v.Import, v.Rule); err != nil {
				return err
			}
		}
		for _, rep := range s.LocalReplaceViolations {
			if _, err := fmt.Fprintf(out, "      ! go.mod local replace: %s (use workspace go.work)\n", rep); err != nil {
				return err
			}
		}
		for _, dep := range s.PlaceholderDeps {
			if _, err := fmt.Fprintf(out, "      ? go.mod dev placeholder: %s (run `goairix proto release` + `goairix stack proto sync`)\n", dep); err != nil {
				return err
			}
		}
	}
	if len(r.DepDrifts) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("Cross-service goairix/* dependency drift:", "跨服务 goairix/* 依赖版本不一致：")); err != nil {
			return err
		}
		for _, d := range r.DepDrifts {
			var parts []string
			var aliases []string
			for a := range d.Versions {
				aliases = append(aliases, a)
			}
			slices.Sort(aliases)
			for _, a := range aliases {
				parts = append(parts, a+"="+d.Versions[a])
			}
			if _, err := fmt.Fprintf(out, "  - %s: %s\n", d.Module, strings.Join(parts, ", ")); err != nil {
				return err
			}
		}
	}
	if len(r.SharedDatabaseWarnings) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("Shared database migration warnings:", "共享数据库迁移提示：")); err != nil {
			return err
		}
		for _, w := range r.SharedDatabaseWarnings {
			if _, err := fmt.Fprintf(out, "  ? %s\n", w.Message(lang)); err != nil {
				return err
			}
		}
	}
	return nil
}

func readGoairixDeps(goModPath, ownModule string) map[string]string {
	b, err := os.ReadFile(goModPath)
	if err != nil {
		return nil
	}
	f, err := modfile.Parse(goModPath, b, nil)
	if err != nil {
		return nil
	}
	ownAPI := strings.TrimSuffix(ownModule, "/") + "/api"
	out := map[string]string{}
	for _, req := range f.Require {
		if strings.HasPrefix(req.Mod.Path, "github.com/goairix/") && req.Mod.Path != ownAPI {
			out[req.Mod.Path] = req.Mod.Version
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func inspectSkillStatus(projectDir string) string {
	mainPath := filepath.Join(projectDir, filepath.FromSlash(scaffold.SkillPath))
	if _, err := os.ReadFile(mainPath); err != nil {
		return "missing"
	}
	for _, f := range skills.CLISkillFiles() {
		p := filepath.Join(projectDir, filepath.FromSlash(scaffold.SkillDir), filepath.FromSlash(f.Path))
		b, err := os.ReadFile(p)
		if err != nil {
			return "outdated"
		}
		if !bytes.Equal(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(f.Data, []byte("\r\n"), []byte("\n"))) {
			return "outdated"
		}
	}
	return "ok"
}

func inspectGoModHygiene(goModPath, ownModule string) ([]string, []string) {
	b, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, nil
	}
	return inspectGoModBytes(b, goModPath, ownModule)
}

func inspectGoModBytes(b []byte, goModPath, ownModule string) ([]string, []string) {
	f, err := modfile.Parse(goModPath, b, nil)
	if err != nil {
		return nil, nil
	}
	var localReplaces, placeholders []string
	for _, rep := range f.Replace {
		if rep.New.Version != "" {
			continue
		}
		p := rep.New.Path
		cleaned := filepath.Clean(filepath.FromSlash(p))
		if filepath.IsAbs(p) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			localReplaces = append(localReplaces, fmt.Sprintf("%s => %s", rep.Old.Path, rep.New.Path))
		}
	}
	ownAPI := strings.TrimSuffix(ownModule, "/") + "/api"
	for _, req := range f.Require {
		if req.Mod.Version == "v0.0.0" && strings.HasSuffix(req.Mod.Path, "/api") && req.Mod.Path != ownAPI {
			placeholders = append(placeholders, fmt.Sprintf("%s@%s", req.Mod.Path, req.Mod.Version))
		}
	}
	return localReplaces, placeholders
}

func readStagedFile(ctx context.Context, dir, relPath string) ([]byte, bool) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "diff", "--cached", "--name-only", "--", relPath).Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return nil, false
	}
	blob, err := exec.CommandContext(ctx, "git", "-C", dir, "show", ":"+relPath).Output()
	if err != nil {
		return nil, false
	}
	return blob, true
}

func inspectHooksConfigured(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--local", "--get", "core.hooksPath").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "scripts/hooks"
}
