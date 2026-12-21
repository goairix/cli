package cli

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

func runBuildCommand(ctx context.Context, lang locale.Language, root string, args []string, workspace bool, out io.Writer) error {
	cmdName := "build"
	if workspace {
		cmdName = "stack build"
	}
	opts, err := parseImageBuildArgs(args, workspace, lang, cmdName)
	if err != nil {
		return err
	}
	if workspace {
		_, err = stack.BuildWorkspaceImages(ctx, root, opts, lang, out)
		return err
	}
	_, err = stack.BuildServiceImage(ctx, root, opts, lang, out)
	return err
}

func parseImageBuildArgs(args []string, allowTargets bool, lang locale.Language, cmdName string) (stack.ImageBuildOptions, error) {
	var opts stack.ImageBuildOptions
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
			if !allowTargets {
				return opts, errors.New(commandUsage(lang, cmdName))
			}
			opts.Targets = append(opts.Targets, a)
			continue
		}

		// Boolean flags (unified --flag / --flag=true / --flag=false)
		if ok, v, err := matchBoolFlag(a, "push"); ok {
			if err != nil {
				return opts, err
			}
			opts.Push = v
			opts.PushExplicit = true
			continue
		}
		if ok, v, err := matchBoolFlag(a, "no-cache"); ok {
			if err != nil {
				return opts, err
			}
			opts.NoCache = v
			continue
		}
		if ok, v, err := matchBoolFlag(a, "dry-run"); ok {
			if err != nil {
				return opts, err
			}
			opts.DryRun = v
			continue
		}
		if ok, v, err := matchBoolFlag(a, "json"); ok {
			if err != nil {
				return opts, err
			}
			opts.JSON = v
			continue
		}

		// Value flags (accept both --name and -name forms)
		norm := a
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 {
			norm = "-" + a
		}
		switch {
		case norm == "--tag" || strings.HasPrefix(norm, "--tag="):
			v, next, err := readVal(i, norm, "--tag")
			if err != nil {
				return opts, err
			}
			opts.Tag, i = v, next
		case norm == "--platform" || strings.HasPrefix(norm, "--platform="):
			v, next, err := readVal(i, norm, "--platform")
			if err != nil {
				return opts, err
			}
			opts.Platforms = append(opts.Platforms, v)
			i = next
		case norm == "--registry" || strings.HasPrefix(norm, "--registry="):
			v, next, err := readVal(i, norm, "--registry")
			if err != nil {
				return opts, err
			}
			opts.Registry, i = v, next
		case norm == "--format" || strings.HasPrefix(norm, "--format="):
			v, next, err := readVal(i, norm, "--format")
			if err != nil {
				return opts, err
			}
			opts.Format, i = v, next
		case norm == "--image" || strings.HasPrefix(norm, "--image="):
			v, next, err := readVal(i, norm, "--image")
			if err != nil {
				return opts, err
			}
			opts.Image, i = v, next
		case norm == "--file" || strings.HasPrefix(norm, "--file=") || a == "-f" || strings.HasPrefix(a, "-f="):
			flagKey := "--file"
			rawArg := norm
			if a == "-f" || strings.HasPrefix(a, "-f=") {
				flagKey = "-f"
				rawArg = a
			}
			v, next, err := readVal(i, rawArg, flagKey)
			if err != nil {
				return opts, err
			}
			opts.Dockerfile, i = v, next
		case norm == "--output" || strings.HasPrefix(norm, "--output="):
			v, next, err := readVal(i, norm, "--output")
			if err != nil {
				return opts, err
			}
			opts.OutputDir, i = v, next
		case norm == "--builder-image" || strings.HasPrefix(norm, "--builder-image="):
			v, next, err := readVal(i, norm, "--builder-image")
			if err != nil {
				return opts, err
			}
			opts.BuilderImage, i = v, next
		case norm == "--runtime-image" || strings.HasPrefix(norm, "--runtime-image="):
			v, next, err := readVal(i, norm, "--runtime-image")
			if err != nil {
				return opts, err
			}
			opts.RuntimeImage, i = v, next
		case norm == "--alpine-mirror" || strings.HasPrefix(norm, "--alpine-mirror="):
			v, next, err := readVal(i, norm, "--alpine-mirror")
			if err != nil {
				return opts, err
			}
			opts.AlpineMirror, i = v, next
		case norm == "--build-arg" || strings.HasPrefix(norm, "--build-arg="):
			v, next, err := readVal(i, norm, "--build-arg")
			if err != nil {
				return opts, err
			}
			k, val, ok := strings.Cut(v, "=")
			if !ok || strings.TrimSpace(k) == "" {
				return opts, locale.Errorf("invalid --build-arg %q (expected KEY=VALUE)", "无效的 --build-arg %q（需要 KEY=VALUE 格式）", v)
			}
			if opts.BuildArgs == nil {
				opts.BuildArgs = map[string]string{}
			}
			opts.BuildArgs[strings.TrimSpace(k)] = val
			i = next
		case norm == "--secret" || strings.HasPrefix(norm, "--secret="):
			v, next, err := readVal(i, norm, "--secret")
			if err != nil {
				return opts, err
			}
			opts.Secrets = append(opts.Secrets, v)
			i = next
		case norm == "--ssh" || strings.HasPrefix(norm, "--ssh="):
			v, next, err := readVal(i, norm, "--ssh")
			if err != nil {
				return opts, err
			}
			opts.SSH = append(opts.SSH, v)
			i = next
		default:
			return opts, errors.New(commandUsage(lang, cmdName))
		}
	}
	return opts, nil
}
