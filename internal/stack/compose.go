package stack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

const (
	defaultEtcdImage = "quay.io/coreos/etcd:v3.5.21"
	composeFileName  = "compose.yaml"
)

type composeDoc struct {
	Name     string                    `yaml:"name"`
	Services map[string]map[string]any `yaml:"services"`
	Volumes  map[string]any            `yaml:"volumes,omitempty"`
}

func composeProjectName(m Manifest) string { return "goairix-" + m.Name }

func composeFilePath(root string) string {
	return filepath.Join(root, ".goairix", composeFileName)
}

func writeInfraCompose(root string, m Manifest, ports AllocatedPorts) (string, error) {
	dir := filepath.Join(root, ".goairix")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	volName := composeProjectName(m) + "-etcd-data"
	doc := composeDoc{
		Name: composeProjectName(m),
		Services: map[string]map[string]any{
			"etcd": {
				"image": defaultEtcdImage,
				"command": []string{
					"etcd",
					"--name=etcd0",
					"--data-dir=/etcd-data",
					"--listen-client-urls=http://0.0.0.0:2379",
					"--advertise-client-urls=http://etcd:2379",
					"--listen-peer-urls=http://0.0.0.0:2380",
					"--initial-advertise-peer-urls=http://etcd:2380",
					"--initial-cluster=etcd0=http://etcd:2380",
					"--initial-cluster-state=new",
				},
				"ports":   []string{fmt.Sprintf("127.0.0.1:%d:2379", ports.Etcd)},
				"volumes": []string{volName + ":/etcd-data"},
			},
		},
		Volumes: map[string]any{
			volName: map[string]any{},
		},
	}
	if m.EtcdUIEnabled() {
		if err := addManagerComposeServices(&doc, root, m, ports); err != nil {
			return "", err
		}
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return "", err
	}
	path := composeFilePath(root)
	if err := os.WriteFile(path, b, 0600); err != nil {
		return "", err
	}
	return path, nil
}

func runDocker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return strings.TrimSpace(string(out)), nil
}

func startInfra(ctx context.Context, root string, m Manifest, ports AllocatedPorts) error {
	if !m.EtcdEnabled() {
		return nil
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return locale.Errorf(
			"infra.etcd is enabled but docker was not found in PATH; install Docker or disable infra.etcd for static local dev",
			"已启用 infra.etcd，但 PATH 中未找到 docker；请安装并启动 Docker，或关闭 infra.etcd 以纯本机模式开发",
		)
	}
	if m.EtcdUIEnabled() {
		if err := ensureManagerImages(ctx, m); err != nil {
			return err
		}
	}
	composePath, err := writeInfraCompose(root, m, ports)
	if err != nil {
		return err
	}
	if _, err := runDocker(ctx, "compose", "-f", composePath, "up", "-d", "--remove-orphans"); err != nil {
		return err
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
	if err := waitEtcdReady(ctx, endpoint); err != nil {
		return err
	}
	if m.EtcdUIEnabled() {
		if err := initManagerIfNeeded(ctx, root, m, ports); err != nil {
			return err
		}
	}
	return nil
}

func stopInfra(ctx context.Context, root string, clean bool) error {
	composePath := composeFilePath(root)
	if _, err := os.Stat(composePath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return nil
	}
	args := []string{"compose", "-f", composePath, "down", "--remove-orphans"}
	if clean {
		args = append(args, "-v")
	}
	_, err := runDocker(ctx, args...)
	return err
}
