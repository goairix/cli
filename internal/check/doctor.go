package check

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"go/version"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

const minGoVersion = "go1.26.11"

// ToolCheck describes one local developer tool inspected by goairix doctor.
type ToolCheck struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	OK       bool   `json:"ok"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

// DoctorReport holds all environment checks.
type DoctorReport struct {
	OK    bool        `json:"ok"`
	Tools []ToolCheck `json:"tools"`
}

// RunDoctor inspects Go SDK, Git, wire, golangci-lint, buf, and optional Docker availability.
func RunDoctor(ctx context.Context, root string) DoctorReport {
	var tools []ToolCheck

	// 1. Go SDK (preferring resolved project/workspace SDK >= workspace goVersion or go1.26.11).
	targetGo := stack.WorkspaceTargetGoVersion(root)
	goCheck := ToolCheck{Name: "go", Required: true}
	if sdk, err := stack.ResolveServiceGo(ctx, root); err == nil {
		goCheck.Path = sdk
		goExe := "go"
		if runtime.GOOS == "windows" {
			goExe = "go.exe"
		}
		cmd := exec.CommandContext(ctx, filepath.Join(sdk, "bin", goExe), "version")
		cmd.Env = append(cmd.Environ(), "GOROOT="+sdk, "GOTOOLCHAIN=local", "GOWORK=off")
		if out, err := cmd.Output(); err == nil {
			fields := strings.Fields(string(out))
			if len(fields) >= 3 {
				goCheck.Version = fields[2]
				goCheck.OK = version.IsValid(goCheck.Version) && version.Compare(goCheck.Version, targetGo) >= 0
			}
		}
	}
	if !goCheck.OK {
		if targetGo != minGoVersion {
			goCheck.Hint = "workspace requires Go >= " + targetGo + "; run `goairix stack sync` or `goairix stack go install`"
		} else {
			goCheck.Hint = "install Go >= " + minGoVersion + " or run `goairix stack go install` for workspace private SDK (.go/)"
		}
	}
	tools = append(tools, goCheck)

	// 2. Git (required).
	tools = append(tools, probeTool(ctx, "git", true, []string{"--version"}, "install Git (Git for Windows on Windows)"))
	// 3. Optional / dev-workflow tools.
	tools = append(tools, probeTool(ctx, "wire", false, nil, "run `make init` or install github.com/google/wire/cmd/wire"))
	tools = append(tools, probeGoTool(ctx, "golangci-lint", []string{"--version"}, targetGo,
		"run `make init` to install golangci-lint v2",
		"GOTOOLCHAIN="+targetGo+" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest",
		""))
	tools = append(tools, probeGoTool(ctx, "shadow", nil, targetGo,
		"optional pre-commit analyzer; run `make init` or install golang.org/x/tools/go/analysis/passes/shadow/cmd/shadow",
		"GOTOOLCHAIN="+targetGo+" go install golang.org/x/tools/go/analysis/passes/shadow/cmd/shadow@latest",
		"will block git pre-commit hook"))
	tools = append(tools, probeTool(ctx, "buf", false, []string{"--version"}, "only needed for gRPC proto services; run `make init`"))
	tools = append(tools, probeDocker(ctx))

	allRequiredOK := true
	for _, tc := range tools {
		if tc.Required && !tc.OK {
			allRequiredOK = false
		}
	}
	return DoctorReport{OK: allRequiredOK, Tools: tools}
}

func probeTool(ctx context.Context, name string, required bool, versionArgs []string, hint string) ToolCheck {
	tc := ToolCheck{Name: name, Required: required}
	p, err := exec.LookPath(name)
	if err != nil {
		tc.Hint = hint
		return tc
	}
	tc.Path = p
	tc.OK = true
	if len(versionArgs) > 0 {
		if out, err := exec.CommandContext(ctx, p, versionArgs...).Output(); err == nil {
			first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			if len(first) <= 80 {
				tc.Version = first
			}
		}
	}
	return tc
}

func probeGoTool(ctx context.Context, name string, versionArgs []string, targetGo, missingHint, reinstallCmd, impact string) ToolCheck {
	tc := probeTool(ctx, name, false, versionArgs, missingHint)
	if !tc.OK || tc.Path == "" {
		return tc
	}
	if info, err := buildinfo.ReadFile(tc.Path); err == nil && info.GoVersion != "" {
		checkGoToolBuildVersion(&tc, info.GoVersion, targetGo, reinstallCmd, impact)
	}
	return tc
}

// checkGoToolBuildVersion verifies that a Go-based static analyzer was compiled with at least
// the Go minor language version targeted by the workspace or generated Goairix projects (e.g. go1.26).
func checkGoToolBuildVersion(tc *ToolCheck, builtWith, targetGo, reinstallCmd, impact string) {
	if !version.IsValid(builtWith) {
		return
	}
	if tc.Version == "" {
		tc.Version = "built with " + builtWith
	}
	if targetGo == "" || !version.IsValid(targetGo) {
		targetGo = minGoVersion
	}
	targetLang := version.Lang(targetGo)
	if version.Compare(version.Lang(builtWith), targetLang) < 0 {
		tc.OK = false
		if impact != "" {
			tc.Hint = fmt.Sprintf("built with %s (< %s, %s); reinstall with: %s", builtWith, targetLang, impact, reinstallCmd)
		} else {
			tc.Hint = fmt.Sprintf("built with %s (< %s); reinstall with: %s", builtWith, targetLang, reinstallCmd)
		}
	}
}

func probeDocker(ctx context.Context) ToolCheck {
	tc := probeTool(ctx, "docker", false, []string{"--version"}, "only needed when local infra containers (etcd/postgres/mysql/redis/rabbitmq/minio) are enabled")
	if !tc.OK {
		return tc
	}
	composeCtx, cancelCompose := context.WithTimeout(ctx, 3*time.Second)
	defer cancelCompose()
	if err := exec.CommandContext(composeCtx, tc.Path, "compose", "version").Run(); err != nil {
		tc.OK = false
		tc.Hint = "docker is installed, but `docker compose` plugin is unavailable (required for local infra containers)"
		return tc
	}
	infoCtx, cancelInfo := context.WithTimeout(ctx, 3*time.Second)
	defer cancelInfo()
	if err := exec.CommandContext(infoCtx, tc.Path, "info", "--format", "{{.ServerVersion}}").Run(); err != nil {
		tc.OK = false
		tc.Hint = "docker is installed, but the Docker daemon is not running (start Docker Desktop / dockerd to use local infra containers)"
		return tc
	}
	return tc
}

// WriteDoctor renders DoctorReport in human-readable or JSON format.
func WriteDoctor(r DoctorReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if _, err := fmt.Fprintln(out, lang.Text("Goairix developer environment check:", "Goairix 本地开发环境检查：")); err != nil {
		return err
	}
	for _, tc := range r.Tools {
		badge := "OK"
		if !tc.OK {
			if tc.Required {
				badge = "FAIL"
			} else if tc.Path != "" {
				badge = "WARN"
			} else {
				badge = "OPTIONAL"
			}
		}
		detail := tc.Version
		if detail == "" {
			detail = tc.Path
		}
		if !tc.OK && tc.Hint != "" {
			detail = tc.Hint
		}
		if _, err := fmt.Fprintf(out, "  [%-8s] %-14s %s\n", badge, tc.Name, detail); err != nil {
			return err
		}
	}
	return nil
}
