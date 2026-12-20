package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

func runStackGo(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer, prompts *stackPrompts, tty bool) error {
	if len(args) == 0 {
		return runStackGoStatus(ctx, lang, root, nil, out)
	}
	sub := args[0]
	if strings.HasPrefix(sub, "-") {
		// Allow `goairix stack go --json` as shorthand for `goairix stack go status --json`.
		return runStackGoStatus(ctx, lang, root, args, out)
	}
	switch sub {
	case "status":
		return runStackGoStatus(ctx, lang, root, args[1:], out)
	case "list":
		return runStackGoList(ctx, lang, root, args[1:], out)
	case "install":
		return runStackGoInstall(ctx, lang, root, args[1:], out, prompts, tty)
	case "use":
		return runStackGoUse(ctx, lang, root, args[1:], out, prompts, tty)
	case "env":
		return runStackGoEnv(ctx, lang, root, args[1:], out)
	case "clean":
		return runStackGoClean(ctx, lang, root, args[1:], out)
	default:
		return errors.New(commandUsage(lang, "stack go"))
	}
}

func runStackGoStatus(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	asJSON := false
	for _, a := range args {
		if ok, v, err := matchBoolFlag(a, "json"); ok {
			if err != nil {
				return err
			}
			asJSON = v
		} else {
			return errors.New(commandUsage(lang, "stack go status"))
		}
	}
	rep, err := stack.CollectWorkspaceGoStatus(ctx, root)
	if err != nil {
		return err
	}
	return writeGoStatusReport(rep, asJSON, lang, out)
}

func writeGoStatusReport(rep stack.GoStatusReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Workspace Go toolchain: %s\n", "工作区 Go 工具链：%s\n"), rep.Workspace); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Target goVersion: %s\n", "  目标 Go 版本：%s\n"), rep.TargetVersion); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("  Selection mode:   %s\n", "  选择模式：     %s\n"), rep.Mode); err != nil {
		return err
	}
	if rep.ActiveRoot != "" {
		ver := rep.ActiveVersion
		if ver == "" {
			ver = rep.TargetVersion
		}
		if _, err := fmt.Fprintf(out, lang.Text("  Active SDK:       %s (%s)\n", "  当前生效 SDK： %s（%s）\n"), ver, rep.ActiveRoot); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(out, lang.Text(
			"  Active SDK:       not installed yet (run `goairix stack go install` or `goairix stack go use <path>`)",
			"  当前生效 SDK： 尚未安装（运行 `goairix stack go install` 或 `goairix stack go use <路径>`）",
		)); err != nil {
			return err
		}
	}
	if rep.Warning != "" {
		if _, err := fmt.Fprintf(out, lang.Text("  Warning:          %s\n", "  警告：         %s\n"), rep.Warning); err != nil {
			return err
		}
	}
	if len(rep.PrivateSDKs) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("\nPrivate SDKs (.go/):", "\n工作区私有 SDK（.go/）：")); err != nil {
			return err
		}
		for _, sdk := range rep.PrivateSDKs {
			mark := " "
			if sdk.Active {
				mark = "*"
			}
			if _, err := fmt.Fprintf(out, "  %s %-12s %s\n", mark, sdk.Version, sdk.Root); err != nil {
				return err
			}
		}
	}
	if len(rep.Services) > 0 {
		if _, err := fmt.Fprintln(out, lang.Text("\nService .goairix.local.mk bindings:", "\n服务本地工具链绑定（.goairix.local.mk）：")); err != nil {
			return err
		}
		for _, s := range rep.Services {
			bound := s.GoRoot
			if bound == "" {
				bound = lang.Text("(auto / workspace default)", "（自动 / 继承工作区默认）")
			}
			if _, err := fmt.Fprintf(out, "  - %-14s %s\n", s.Alias, bound); err != nil {
				return err
			}
		}
	}
	return nil
}

func runStackGoList(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	asJSON := false
	for _, a := range args {
		if ok, v, err := matchBoolFlag(a, "json"); ok {
			if err != nil {
				return err
			}
			asJSON = v
		} else {
			return errors.New(commandUsage(lang, "stack go list"))
		}
	}
	rep, err := stack.ListWorkspaceGoSDKs(ctx, root)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Target goVersion: %s\n", "工作区目标 Go 版本：%s\n"), rep.TargetVersion); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, lang.Text("\nWorkspace private SDKs (.go/):", "\n工作区私有 SDK（.go/）：")); err != nil {
		return err
	}
	if len(rep.PrivateSDKs) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  (none — run `goairix stack go install`)", "  （无，可运行 `goairix stack go install` 下载）")); err != nil {
			return err
		}
	} else {
		for _, sdk := range rep.PrivateSDKs {
			mark := " "
			if sdk.Active {
				mark = "*"
			}
			if _, err := fmt.Fprintf(out, "  %s %-12s %s\n", mark, sdk.Version, sdk.Root); err != nil {
				return err
			}
		}
	}
	if _, err := fmt.Fprintln(out, lang.Text("\nCompatible local Go SDKs:", "\n本机已安装的兼容 Go SDK：")); err != nil {
		return err
	}
	if len(rep.LocalSDKs) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  (none found >= target version)", "  （未发现满足目标版本的本机 Go SDK）")); err != nil {
			return err
		}
	} else {
		for _, sdk := range rep.LocalSDKs {
			mark := " "
			if rep.ActiveRoot != "" && stack.SameCleanPath(sdk.Root, rep.ActiveRoot) {
				mark = "*"
			}
			if _, err := fmt.Fprintf(out, "  %s %-12s %s\n", mark, sdk.Version, sdk.Root); err != nil {
				return err
			}
		}
	}
	return nil
}

func runStackGoInstall(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer, prompts *stackPrompts, tty bool) error {
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		return errors.New(commandUsage(lang, "stack go install"))
	}
	ver := ""
	if len(args) == 1 {
		ver = args[0]
	}
	var askProxy stack.ProxyPrompt
	if tty && prompts != nil {
		askProxy = prompts.askProxy
	}
	runCtx := stack.WithProgressOutput(ctx, out, lang, tty)
	sdk, err := stack.InstallWorkspaceGo(runCtx, root, ver, askProxy)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, lang.Text("Installed workspace Go SDK %s at %s\n", "已在工作区安装 Go SDK %s：%s\n"), sdk.Version, sdk.Root)
	return err
}

func runStackGoUse(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer, prompts *stackPrompts, tty bool) error {
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		return errors.New(commandUsage(lang, "stack go use"))
	}
	target := ""
	if len(args) == 1 {
		target = args[0]
	} else if tty && prompts != nil {
		picked, err := prompts.pickWorkspaceGoTarget(root)
		if err != nil {
			return err
		}
		target = picked
	} else {
		return errors.New(commandUsage(lang, "stack go use"))
	}
	var askProxy stack.ProxyPrompt
	if tty && prompts != nil {
		askProxy = prompts.askProxy
	}
	runCtx := stack.WithProgressOutput(ctx, out, lang, tty)
	rep, err := stack.UseWorkspaceGo(runCtx, root, target, askProxy)
	if err != nil {
		return err
	}
	return writeGoStatusReport(rep, false, lang, out)
}

func runStackGoEnv(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	f := flag.NewFlagSet("stack go env", flag.ContinueOnError)
	format := f.String("format", "shell", lang.Text("output format: shell, env, or json", "输出格式：shell、env 或 json"))
	if err := parseFlags(f, args, lang, out); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New(commandUsage(lang, "stack go env"))
	}
	rep, err := stack.ResolveWorkspaceGoEnv(ctx, root)
	if err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(*format)) {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	case "env":
		_, err = fmt.Fprintf(out, "GOROOT=%s\nGOTOOLCHAIN=%s\nPATH_PREPEND=%s\n", rep.GoRoot, rep.GoToolchain, rep.BinDir)
		return err
	case "shell":
		if runtime.GOOS == "windows" {
			_, err = fmt.Fprintf(out, "$env:GOROOT=%q\n$env:GOTOOLCHAIN=%q\n$env:PATH=%q + \";\" + $env:PATH\n", rep.GoRoot, rep.GoToolchain, rep.BinDir)
			return err
		}
		_, err = fmt.Fprintf(out, "export GOROOT=%q\nexport GOTOOLCHAIN=%q\nexport PATH=%q:\"$PATH\"\n", rep.GoRoot, rep.GoToolchain, rep.BinDir)
		return err
	default:
		return locale.Errorf("unsupported format %q (use shell, env, or json)", "不支持的格式 %q（可选 shell、env 或 json）", *format)
	}
}

func runStackGoClean(ctx context.Context, lang locale.Language, root string, args []string, out io.Writer) error {
	all := false
	for _, a := range args {
		if ok, v, err := matchBoolFlag(a, "all"); ok {
			if err != nil {
				return err
			}
			all = v
		} else {
			return errors.New(commandUsage(lang, "stack go clean"))
		}
	}
	removed, err := stack.CleanWorkspaceGo(ctx, root, all)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		_, err = fmt.Fprintln(out, lang.Text("No unused private Go SDKs to clean.", "没有可清理的未使用私有 Go SDK。"))
		return err
	}
	_, err = fmt.Fprintf(out, lang.Text("Removed private Go SDK(s): %s\n", "已清理工作区私有 Go SDK：%s\n"), strings.Join(removed, ", "))
	return err
}
