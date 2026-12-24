package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func runAdoptCommand(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	var (
		opts       scaffold.AdoptOptions
		dryRun     bool
		asJSON     bool
		rawComps   string
	)
	readVal := func(i int, raw, name string) (string, int, error) {
		if v, ok := strings.CutPrefix(raw, name+"="); ok {
			return v, i, nil
		}
		if i+1 >= len(args) {
			return "", i, locale.Errorf("flag needs an argument: %s", "选项缺少参数：%s", name)
		}
		return args[i+1], i + 1, nil
	}

	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return errors.New(commandUsage(lang, "adopt"))
		}
		if ok, v, err := matchBoolFlag(a, "skill"); ok {
			if err != nil {
				return err
			}
			opts.InstallSkill = v
			continue
		}
		if ok, v, err := matchBoolFlag(a, "force"); ok {
			if err != nil {
				return err
			}
			opts.Force = v
			continue
		}
		if ok, v, err := matchBoolFlag(a, "dry-run"); ok {
			if err != nil {
				return err
			}
			dryRun = v
			continue
		}
		if ok, v, err := matchBoolFlag(a, "json"); ok {
			if err != nil {
				return err
			}
			asJSON = v
			continue
		}

		norm := a
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 {
			norm = "-" + a
		}
		switch {
		case norm == "--name" || strings.HasPrefix(norm, "--name="):
			v, next, err := readVal(i, norm, "--name")
			if err != nil {
				return err
			}
			opts.Name = v
			i = next
		case norm == "--components" || strings.HasPrefix(norm, "--components="):
			v, next, err := readVal(i, norm, "--components")
			if err != nil {
				return err
			}
			rawComps = v
			i = next
		default:
			return errors.New(commandUsage(lang, "adopt"))
		}
	}

	if strings.TrimSpace(rawComps) != "" {
		opts.Components = newComponents(rawComps)
	}

	plan, err := scaffold.PlanAdopt(root, opts)
	if err != nil {
		return err
	}

	report := plan.Report
	if dryRun {
		report.DryRun = true
	} else {
		report, err = scaffold.ApplyAdopt(ctx, plan, opts.InstallSkill)
		if err != nil {
			return err
		}
	}
	return writeAdoptReport(report, asJSON, lang, out)
}

func writeAdoptReport(r scaffold.AdoptReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	action := lang.Text("Adopted service", "已纳管服务")
	if r.DryRun {
		action = lang.Text("[dry-run] Would adopt service", "[dry-run] 预计纳管服务")
	}
	if _, err := fmt.Fprintf(out, "%s: %s (%s)\n", action, r.Name, r.Module); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Mode: %s | Config: %s (app.name=%s)\n", "  模式：%s | 配置文件：%s（app.name=%s）\n"),
		r.Mode, r.ConfigFile, r.AppName); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Components: %s\n", "  组件：%s\n"), strings.Join(r.Components, ", ")); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Capabilities: -config=%t | CONFIG_CENTER_TYPE=%t | wire=%t | ddd=%t | Dockerfile=%t | .golangci.yml=%t\n",
		"  探测能力：-config=%t | CONFIG_CENTER_TYPE=%t | wire=%t | ddd=%t | Dockerfile=%t | .golangci.yml=%t\n"),
		r.SupportsConfigFlag, r.SupportsConfigEnv, r.HasWire, r.HasDDDLayout, r.HasDockerfile, r.HasGolangci); err != nil {
		return err
	}
	if r.SkillInstalled {
		if _, err := fmt.Fprintln(out, lang.Text("  AI skill: installed (.agents/skills/goairix-cli/)", "  AI 技能：已安装（.agents/skills/goairix-cli/）")); err != nil {
			return err
		}
	}
	if len(r.Warnings) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  Notes:", "  注意事项：")); err != nil {
			return err
		}
		for _, w := range r.Warnings {
			if _, err := fmt.Fprintf(out, "    - %s\n", w); err != nil {
				return err
			}
		}
	}
	if !r.DryRun {
		if _, err := fmt.Fprintln(out, lang.Text("  Wrote .goairix.yaml (mode: adopted). You can now register it with `goairix stack service add` or run `goairix check`.",
			"  已写入 .goairix.yaml（mode: adopted）。现在可使用 `goairix stack service add` 登记到工作区或运行 `goairix check`。")); err != nil {
			return err
		}
	}
	return nil
}
