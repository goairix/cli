package stack

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goairix/cli/internal/locale"
)

// LogOptions controls stack logs output.
type LogOptions struct {
	Follow     bool
	Tail       string
	Since      string
	Timestamps bool
}

// Logs displays logs for a native service, managed gateway, optional etcd/etcd-manager container,
// or all workspace native logs when target is empty.
func Logs(ctx context.Context, root, target string, opts LogOptions, out, errOut io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	tailLines := 100
	if opts.Tail != "" {
		if opts.Tail == "all" {
			tailLines = 0
		} else {
			n, err := strconv.Atoi(opts.Tail)
			if err != nil || n < 0 {
				return locale.Errorf("invalid --tail value %q", "无效的 --tail 参数 %q", opts.Tail)
			}
			tailLines = n
		}
	}

	switch target {
	case "etcd", "etcd-manager", "postgres", "mysql", "redis", "rabbitmq", "minio":
		var enabled, local bool
		switch target {
		case "etcd":
			enabled, local = m.EtcdEnabled(), m.EtcdEnabled()
		case "etcd-manager":
			enabled, local = m.EtcdUIEnabled(), m.EtcdUIEnabled()
		case "postgres":
			enabled, local = m.PostgresEnabled(), m.PostgresLocal()
		case "mysql":
			enabled, local = m.MySQLEnabled(), m.MySQLLocal()
		case "redis":
			enabled, local = m.RedisEnabled(), m.RedisLocal()
		case "rabbitmq":
			enabled, local = m.RabbitMQEnabled(), m.RabbitMQLocal()
		case "minio":
			enabled, local = m.MinIOEnabled(), m.MinIOLocal()
		}
		if !enabled {
			return locale.Errorf("%s is not enabled in this workspace", "当前工作区未启用 %s", target)
		}
		if !local {
			return locale.Errorf("%s is configured as external and has no local container logs", "%s 配置为外部实例，无本地容器日志", target)
		}
		return dockerInfraLogs(ctx, root, target, opts, out, errOut)
	}

	if target != "" {
		isGateway := target == "gateway" && m.GatewayEnabled()
		if !isGateway {
			if _, ok := m.Services[target]; !ok {
				return locale.Errorf("unknown log target %q", "未知的日志目标 %q", target)
			}
		}
		logPath := filepath.Join(root, ".goairix", "logs", target+".log")
		return streamLocalLog(ctx, logPath, "", tailLines, opts.Follow, out)
	}

	// Empty target: aggregate all local native service logs (and gateway if enabled).
	var targets []string
	if m.GatewayEnabled() {
		targets = append(targets, "gateway")
	}
	targets = append(targets, keys(m.Services)...)
	if len(targets) == 0 {
		return nil
	}
	if !opts.Follow {
		for _, name := range targets {
			logPath := filepath.Join(root, ".goairix", "logs", name+".log")
			if _, err := os.Stat(logPath); errors.Is(err, os.ErrNotExist) {
				continue
			}
			_ = streamLocalLog(ctx, logPath, "["+name+"] ", tailLines, false, out)
		}
		return nil
	}
	var mu sync.Mutex
	safeOut := &lockedWriter{w: out, mu: &mu}
	var wg sync.WaitGroup
	for _, name := range targets {
		logPath := filepath.Join(root, ".goairix", "logs", name+".log")
		wg.Add(1)
		go func(alias, path string) {
			defer wg.Done()
			_ = streamLocalLog(ctx, path, "["+alias+"] ", tailLines, true, safeOut)
		}(name, logPath)
	}
	wg.Wait()
	return nil
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func streamLocalLog(ctx context.Context, path, prefix string, tailLines int, follow bool, out io.Writer) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return locale.Errorf("no log file yet at %s (run stack up first)", "日志文件 %s 尚不存在（请先运行 stack up）", path)
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if tailLines > 0 && len(lines) > tailLines {
			lines = lines[len(lines)-tailLines:]
		}
		for _, line := range lines {
			if _, err := fmt.Fprintf(out, "%s%s\n", prefix, line); err != nil {
				return err
			}
		}
	}
	if !follow {
		return nil
	}
	offset := int64(len(data))
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.Size() < offset {
			offset = 0
		}
		if info.Size() == offset {
			continue
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if _, err := fmt.Fprintf(out, "%s%s\n", prefix, sc.Text()); err != nil {
				return err
			}
		}
		if pos, err := f.Seek(0, io.SeekCurrent); err == nil {
			offset = pos
		}
	}
}

func dockerInfraLogs(ctx context.Context, root, target string, opts LogOptions, out, errOut io.Writer) error {
	composePath := composeFilePath(root)
	if _, err := os.Stat(composePath); errors.Is(err, os.ErrNotExist) {
		return locale.Errorf("infra is not initialized yet; run stack up first", "本地底座尚未启动，请先运行 stack up")
	}
	args := []string{"compose", "-f", composePath, "logs"}
	if opts.Follow {
		args = append(args, "-f")
	}
	if opts.Timestamps {
		args = append(args, "-t")
	}
	if opts.Tail != "" {
		args = append(args, "--tail", opts.Tail)
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	args = append(args, target)
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout = out
	cmd.Stderr = errOut
	return cmd.Run()
}
