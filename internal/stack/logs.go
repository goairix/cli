package stack

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// LogOptions controls how container logs are fetched for a stack service.
type LogOptions struct {
	Follow     bool
	Timestamps bool
	Tail       string
	Since      string
}

// Logs streams container logs for a declared stack target (business service, managed gateway,
// managed etcd member, or etcd-manager component) directly to out.
func Logs(ctx context.Context, root, alias string, opts LogOptions, out, errOut io.Writer) error {
	m, err := Load(root)
	if err != nil {
		return err
	}
	allowed, err := planComposeServices(m)
	if err != nil {
		return err
	}
	if !slices.Contains(allowed, alias) {
		return locale.Errorf("unknown stack target %q", "stack 中没有目标 %q", alias)
	}
	if opts.Tail != "" && opts.Tail != "all" {
		n, err := strconv.Atoi(opts.Tail)
		if err != nil || n < 0 {
			return locale.Errorf("invalid --tail value %q (use a non-negative integer or \"all\")", "--tail 的值 %q 无效，请填写非负整数或 all", opts.Tail)
		}
	}
	realRoot, err := canonicalPath(root)
	if err != nil {
		return err
	}
	project, err := runtimeProject(realRoot)
	if err != nil {
		return err
	}
	container := project + "-" + alias
	actual, err := inspectResource(ctx, "container", container)
	if err != nil {
		return err
	}
	if actual.ID == "" {
		return locale.Errorf("container %s not found; run goairix stack up first", "未找到容器 %s，请先运行 goairix stack up", container)
	}
	args := []string{"logs"}
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Timestamps {
		args = append(args, "--timestamps")
	}
	if opts.Tail != "" {
		args = append(args, "--tail", opts.Tail)
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	args = append(args, actual.ID)
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = out
	if errOut != nil {
		cmd.Stderr = errOut
	} else {
		cmd.Stderr = out
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("docker logs %s: %w", strings.TrimSpace(container), err)
	}
	return nil
}
