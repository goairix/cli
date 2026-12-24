package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/check"
	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
	"github.com/goairix/cli/internal/stack"
)

// ContextCLIInfo describes the active CLI binary and embedded template pack.
type ContextCLIInfo struct {
	CLIVersion      string `json:"cli_version"`
	TemplateVersion string `json:"template_version"`
	AppCommit       string `json:"app_commit"`
}

// AgentDocsInfo reports which standard AI Agent guide/skill files exist at the target root.
type AgentDocsInfo struct {
	AgentsMD bool `json:"agents_md"`
	ClaudeMD bool `json:"claude_md"`
	GeminiMD bool `json:"gemini_md"`
	SkillMD  bool `json:"skill_md"`
}

// ServiceContext holds the read-only snapshot for a single Goairix service directory.
type ServiceContext struct {
	Report     check.ServiceReport      `json:"report"`
	Components []string                 `json:"components"`
	Proto      *stack.ProtoStatusReport `json:"proto,omitempty"`
	AgentDocs  AgentDocsInfo            `json:"agent_docs"`
}

// WorkspaceContext holds the read-only snapshot for a Goairix v2 multi-service workspace.
type WorkspaceContext struct {
	Status     stack.WorkspaceStatus      `json:"status"`
	Routes     stack.RoutesReport         `json:"routes"`
	Check      check.WorkspaceReport      `json:"check"`
	Proto      stack.WorkspaceProtoReport `json:"proto"`
	Components map[string][]string        `json:"components,omitempty"`
	AgentDocs  AgentDocsInfo              `json:"agent_docs"`
}

// ContextReport is the aggregated read-only snapshot emitted by `goairix context` and `goairix stack context`.
type ContextReport struct {
	Mode          string            `json:"mode"` // "workspace" | "service" | "empty"
	Root          string            `json:"root"`
	WorkspaceRoot string            `json:"workspace_root,omitempty"`
	CLI           ContextCLIInfo    `json:"cli"`
	Workspace     *WorkspaceContext `json:"workspace,omitempty"`
	Service       *ServiceContext   `json:"service,omitempty"`
	Warnings      []string          `json:"warnings,omitempty"`
}

func runContextCommand(ctx context.Context, lang locale.Language, root string, args []string, requireWorkspace bool, out io.Writer) error {
	usageCmd := "context"
	if requireWorkspace {
		usageCmd = "stack context"
	}
	var asJSON bool
	if len(args) > 1 {
		return errors.New(commandUsage(lang, usageCmd))
	}
	if len(args) == 1 {
		ok, v, ferr := matchBoolFlag(args[0], "json")
		if ferr != nil {
			return ferr
		}
		if !ok {
			return errors.New(commandUsage(lang, usageCmd))
		}
		asJSON = v
	}

	report, err := collectContextReport(ctx, root, requireWorkspace)
	if err != nil {
		return err
	}
	return writeContextReport(report, asJSON, lang, out)
}

func collectContextReport(ctx context.Context, root string, requireWorkspace bool) (ContextReport, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return ContextReport{}, err
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return ContextReport{}, err
	}
	rep := ContextReport{
		Mode: "empty",
		Root: abs,
		CLI: ContextCLIInfo{
			CLIVersion:      scaffold.Version,
			TemplateVersion: pack.Lock.Version,
			AppCommit:       pack.Lock.AppCommit,
		},
	}

	hasStack := fileExists(filepath.Join(abs, stack.ManifestFile))
	hasService := fileExists(filepath.Join(abs, ".goairix.yaml"))

	if requireWorkspace || hasStack {
		wsCtx, wsWarnings, err := collectWorkspaceContext(ctx, abs)
		if err != nil {
			return ContextReport{}, err
		}
		rep.Mode = "workspace"
		rep.WorkspaceRoot = wsCtx.Status.Root
		rep.Workspace = &wsCtx
		rep.Warnings = wsWarnings
		return rep, nil
	}

	if hasService {
		svcCtx, svcWarnings, err := collectServiceContext(ctx, abs)
		if err != nil {
			return ContextReport{}, err
		}
		rep.Mode = "service"
		rep.WorkspaceRoot = findParentWorkspaceRoot(abs)
		rep.Service = &svcCtx
		rep.Warnings = svcWarnings
		return rep, nil
	}

	if parentWS := findParentWorkspaceRoot(abs); parentWS != "" {
		rep.WorkspaceRoot = parentWS
	}
	rep.Warnings = []string{"no .goairix.yaml or goairix.stack.yaml found in current directory"}
	return rep, nil
}

func collectWorkspaceContext(ctx context.Context, root string) (WorkspaceContext, []string, error) {
	statusRep, err := stack.CollectStatus(ctx, root)
	if err != nil {
		return WorkspaceContext{}, nil, err
	}
	routesRep, err := stack.InspectRoutes(root)
	if err != nil {
		return WorkspaceContext{}, nil, err
	}
	checkRep, err := check.CheckWorkspace(ctx, root)
	if err != nil {
		return WorkspaceContext{}, nil, err
	}
	protoRep, err := stack.InspectWorkspaceProto(ctx, root)
	if err != nil {
		return WorkspaceContext{}, nil, err
	}

	comps := make(map[string][]string, len(checkRep.Services))
	for _, svc := range checkRep.Services {
		if list := readProjectComponents(svc.Path); len(list) > 0 {
			key := svc.Alias
			if key == "" {
				key = svc.Name
			}
			comps[key] = list
		}
	}

	docs := inspectAgentDocs(statusRep.Root)
	var warnings []string
	if statusRep.Gateway != nil && statusRep.Gateway.PendingClone {
		warnings = append(warnings, "gateway repository is not cloned yet (run `goairix stack sync`)")
	}
	for _, s := range statusRep.Services {
		if s.PendingClone {
			warnings = append(warnings, fmt.Sprintf("service %q is not cloned yet (run `goairix stack sync`)", s.Alias))
		}
	}
	for _, svc := range checkRep.Services {
		label := svc.Alias
		if label == "" {
			label = svc.Name
		}
		warnings = append(warnings, summarizeServiceWarnings(label, svc)...)
	}
	for _, drift := range checkRep.DepDrifts {
		warnings = append(warnings, fmt.Sprintf("dependency drift on %s across workspace services (run `goairix stack deps sync --dry-run`)", drift.Module))
	}
	for _, w := range checkRep.SharedDatabaseWarnings {
		warnings = append(warnings, w.Message(locale.English))
	}
	for _, c := range protoRep.Consumers {
		if c.Status == "outdated" {
			warnings = append(warnings, fmt.Sprintf("service %q uses %s@%s behind %s (run `goairix stack proto sync`)", c.Caller, c.Module, c.CurrentVersion, c.LatestVersion))
		}
	}
	if goStatus, err := stack.CollectWorkspaceGoStatus(ctx, statusRep.Root); err == nil && !goStatus.Ready && goStatus.Warning != "" {
		warnings = append(warnings, goStatus.Warning)
	}
	if !docs.AgentsMD {
		warnings = append(warnings, "workspace AGENTS.md is missing (run `goairix stack sync` to generate)")
	}

	return WorkspaceContext{
		Status:     statusRep,
		Routes:     routesRep,
		Check:      checkRep,
		Proto:      protoRep,
		Components: comps,
		AgentDocs:  docs,
	}, warnings, nil
}

func collectServiceContext(ctx context.Context, root string) (ServiceContext, []string, error) {
	rep, err := check.CheckService(ctx, root)
	if err != nil {
		return ServiceContext{}, nil, err
	}
	comps := readProjectComponents(root)
	if comps == nil {
		comps = []string{}
	}
	var protoPtr *stack.ProtoStatusReport
	if fileExists(filepath.Join(root, "api", "go.mod")) {
		if pr, perr := stack.InspectProtoStatus(ctx, root); perr == nil {
			protoPtr = &pr
		}
	}
	docs := inspectAgentDocs(root)
	warnings := summarizeServiceWarnings(rep.Name, rep)
	if protoPtr != nil && (protoPtr.Dirty || protoPtr.UnreleasedCommits > 0) {
		warnings = append(warnings, fmt.Sprintf("api/ contract %s has unreleased changes (run `goairix proto release` before publishing)", protoPtr.APIModule))
	}
	return ServiceContext{
		Report:     rep,
		Components: comps,
		Proto:      protoPtr,
		AgentDocs:  docs,
	}, warnings, nil
}

func summarizeServiceWarnings(label string, svc check.ServiceReport) []string {
	var out []string
	if len(svc.DDDViolations) > 0 {
		out = append(out, fmt.Sprintf("service %q has %d DDD layer violation(s)", label, len(svc.DDDViolations)))
	}
	if len(svc.LocalReplaceViolations) > 0 {
		out = append(out, fmt.Sprintf("service %q has %d forbidden local go.mod replace directive(s)", label, len(svc.LocalReplaceViolations)))
	}
	if len(svc.PlaceholderDeps) > 0 {
		out = append(out, fmt.Sprintf("service %q references unreleased local api placeholder(s): %s", label, strings.Join(svc.PlaceholderDeps, ", ")))
	}
	if svc.Mode != scaffold.ModeAdopted && !svc.TemplateUpToDate {
		out = append(out, fmt.Sprintf("service %q template %s is behind %s (run `goairix upgrade --dry-run`)", label, svc.TemplateVersion, svc.LatestTemplate))
	}
	return out
}

func readProjectComponents(dir string) []string {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = r.Close() }()
	p, err := scaffold.ReadProject(r)
	if err != nil {
		return nil
	}
	comps := slices.Clone(p.Components)
	slices.Sort(comps)
	return comps
}

func inspectAgentDocs(dir string) AgentDocsInfo {
	return AgentDocsInfo{
		AgentsMD: fileExists(filepath.Join(dir, "AGENTS.md")),
		ClaudeMD: fileExists(filepath.Join(dir, "CLAUDE.md")),
		GeminiMD: fileExists(filepath.Join(dir, "GEMINI.md")),
		SkillMD:  fileExists(filepath.Join(dir, filepath.FromSlash(scaffold.SkillPath))),
	}
}

func findParentWorkspaceRoot(dir string) string {
	cur := filepath.Dir(dir)
	for {
		if fileExists(filepath.Join(cur, stack.ManifestFile)) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func writeContextReport(rep ContextReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Mode: %s (%s)\nCLI:  %s (templates %s)\n", "模式：%s（%s）\nCLI：%s（模板 %s）\n"),
		rep.Mode, rep.Root, rep.CLI.CLIVersion, rep.CLI.TemplateVersion); err != nil {
		return err
	}
	if rep.Workspace != nil {
		ws := rep.Workspace
		running := 0
		for _, s := range ws.Status.Services {
			if s.Running {
				running++
			}
		}
		if _, err := fmt.Fprintf(out, lang.Text("Workspace: %s (%d service(s), %d running, %d HTTP route(s), %d gRPC edge(s))\n", "工作区：%s（共 %d 个服务，%d 个运行中，%d 条 HTTP 路由，%d 条 gRPC 调用边）\n"),
			ws.Status.Name, len(ws.Status.Services), running, len(ws.Routes.HTTPRoutes), len(ws.Routes.GRPCEdges)); err != nil {
			return err
		}
		for _, s := range ws.Status.Services {
			state := "stopped"
			if s.PendingClone {
				state = "not-cloned"
			} else if s.Running {
				state = "running"
			}
			comps := strings.Join(ws.Components[s.Alias], ",")
			if _, err := fmt.Fprintf(out, "  - %-14s %-10s components=[%s] config=%s\n", s.Alias, state, comps, s.ConfigMode); err != nil {
				return err
			}
		}
	}
	if rep.Service != nil {
		svc := rep.Service
		if rep.WorkspaceRoot != "" {
			if _, err := fmt.Fprintf(out, lang.Text("Parent workspace: %s\n", "所属工作区：%s\n"), rep.WorkspaceRoot); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(out, lang.Text("Service: %s (%s)\nComponents: %s\nTemplate: %s (up_to_date=%v)\n", "服务：%s（%s）\n组件：%s\n模板：%s（最新=%v）\n"),
			svc.Report.Name, svc.Report.Module, strings.Join(svc.Components, ", "), svc.Report.TemplateVersion, svc.Report.TemplateUpToDate); err != nil {
			return err
		}
	}
	if len(rep.Warnings) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("Warnings:", "告警：")); err != nil {
			return err
		}
		for _, w := range rep.Warnings {
			if _, err := fmt.Fprintf(out, "  ! %s\n", w); err != nil {
				return err
			}
		}
	}
	return nil
}
