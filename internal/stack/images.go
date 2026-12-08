package stack

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"
)

//go:embed assets/service.Dockerfile
var serviceRecipe []byte

const builderTag = "golang:1.26.11"
const etcdTag = "quay.io/coreos/etcd:v3.5.21"

func digest(data []byte) string { d := sha256.Sum256(data); return hex.EncodeToString(d[:]) }

func docker(ctx context.Context, args ...string) (string, error) {
	return dockerEnv(ctx, nil, args...)
}

func dockerEnv(ctx context.Context, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func saveFile(path string, data []byte) error {
	d, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	name := filepath.Base(path)
	old, err := regularFile(d, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && bytes.Equal(old, data) {
		return nil
	}
	return replaceFile(d, name, old, data, 0600)
}

type imageLock struct {
	Version int               `yaml:"version"`
	Recipe  string            `yaml:"serviceRecipeSHA256"`
	Builder string            `yaml:"builder"`
	Etcd    string            `yaml:"etcd,omitempty"`
	Manager string            `yaml:"etcdManagerCommit,omitempty"`
	Gateway string            `yaml:"gatewayCommit,omitempty"`
	Helper  string            `yaml:"helperSourcesSHA256,omitempty"`
	Custom  map[string]string `yaml:"buildImages,omitempty"`
}

var lockedDigest = regexp.MustCompile(`^[a-z0-9][a-z0-9.:/_-]*@sha256:[0-9a-f]{64}$`)

func lockImage(ctx context.Context, tag, locked string) (string, error) {
	ref := tag
	if locked != "" {
		if !lockedDigest.MatchString(locked) {
			return "", fmt.Errorf("invalid locked image for %s", tag)
		}
		ref = locked
	}
	image, err := docker(ctx, "image", "inspect", "--format", "{{json .RepoDigests}}", ref)
	if err != nil {
		if _, err = docker(ctx, "pull", ref); err != nil {
			return "", err
		}
		image, err = docker(ctx, "image", "inspect", "--format", "{{json .RepoDigests}}", ref)
		if err != nil {
			return "", err
		}
	}
	var digests []string
	if err = json.Unmarshal([]byte(image), &digests); err != nil {
		return "", err
	}
	repo, _, _ := strings.Cut(tag, "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	repo = strings.TrimPrefix(strings.TrimPrefix(repo, "docker.io/"), "library/")
	for _, d := range digests {
		if lockedDigest.MatchString(d) && strings.HasPrefix(d, repo+"@") && (locked == "" || locked == d) {
			return d, nil
		}
	}
	return "", fmt.Errorf("image %s lacks a verified repository digest", ref)
}

func lockImages(ctx context.Context, root string, m Manifest) (imageLock, error) {
	path := filepath.Join(root, "goairix.stack.lock")
	l := imageLock{Version: 1, Recipe: digest(serviceRecipe)}
	data, err := os.ReadFile(path)
	if err == nil {
		l = imageLock{}
		if err = yaml.Unmarshal(data, &l); err != nil {
			return l, err
		}
		if l.Version != 1 || l.Recipe != digest(serviceRecipe) {
			return l, fmt.Errorf("stack runtime recipe differs from goairix.stack.lock")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return l, err
	}
	l.Builder, err = lockImage(ctx, builderTag, l.Builder)
	if err != nil {
		return l, err
	}
	if len(m.Backends) > 0 {
		h := EtcdHelperDigest()
		if !compatibleHelper(l.Helper) {
			return l, errors.New("locked etcd helper differs from installed release")
		}
		l.Helper = h
	}
	for _, b := range m.Backends {
		if b.Mode == "managed" {
			if l.Manager != "" && l.Manager != managerCommit {
				return l, errors.New("unsupported locked etcd-manager commit")
			}
			l.Manager = managerCommit
			l.Etcd, err = lockImage(ctx, etcdTag, l.Etcd)
			if err != nil {
				return l, err
			}
			break
		}
	}
	if m.Gateway != nil && m.Gateway.Mode == "managed" {
		g := m.Gateway
		// The legacy lock identifies the default checkout; custom branches follow the service clone policy.
		if g.Repo != "" {
			l.Gateway = ""
		} else if l.Gateway == "" {
			l.Gateway = gatewayCommit
		}
		m = m.withService("gateway", g.source())
	}
	for _, alias := range keys(m.Services) {
		s := m.Services[alias]
		if s.Build == nil {
			continue
		}
		rootDir, err := os.OpenRoot(servicePath(root, s.Path))
		if err != nil {
			return l, err
		}
		src, err := rootDir.ReadFile(s.Build.Dockerfile)
		_ = rootDir.Close()
		if err != nil {
			return l, err
		}
		if l.Custom == nil {
			l.Custom = map[string]string{}
		}
		_, err = pinRecipe(src, func(ref string) (string, error) {
			pinned, err := lockImage(ctx, ref, l.Custom[ref])
			if err == nil {
				l.Custom[ref] = pinned
			}
			return pinned, err
		})
		if err != nil {
			return l, fmt.Errorf("%s dockerfile: %w", alias, err)
		}
	}
	platform, err := docker(ctx, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	if err != nil {
		return l, err
	}
	if selected := os.Getenv("DOCKER_DEFAULT_PLATFORM"); selected != "" {
		platform = selected
	}
	for _, ref := range []string{l.Builder, l.Etcd} {
		if ref == "" {
			continue
		}
		value, err := docker(ctx, "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", ref)
		if err != nil {
			return l, err
		}
		if value != platform && !strings.HasPrefix(platform, value+"/") {
			return l, fmt.Errorf("locked image %s has platform %s; Docker selected %s", ref, value, platform)
		}
	}
	out, err := yaml.Marshal(l)
	if err != nil {
		return l, err
	}
	return l, saveFile(path, out)
}

func checkLocalModules(contextDir string) error {
	root, err := filepath.EvalSymlinks(contextDir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	mf, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return err
	}
	for _, r := range mf.Replace {
		if r.New.Version != "" {
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join(root, r.New.Path))
		rel, relErr := filepath.Rel(root, target)
		if filepath.IsAbs(r.New.Path) || err != nil || relErr != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("replace %s => %s is missing or outside Docker build context", r.Old.Path, r.New.Path)
		}
	}
	return nil
}

// Pin all base images without translating the rest of the user's Dockerfile.
func pinRecipe(src []byte, resolve func(string) (string, error)) ([]byte, error) {
	lines := strings.Split(string(src), "\n")
	stages := map[string]bool{"scratch": true}
	for i, line := range lines {
		parts := strings.Fields(line)
		if len(parts) == 0 || !strings.EqualFold(parts[0], "FROM") {
			continue
		}
		n := 1
		for n < len(parts) && strings.HasPrefix(parts[n], "--") {
			n++
		}
		if n >= len(parts) {
			return nil, errors.New("invalid FROM instruction")
		}
		ref := parts[n]
		if !stages[strings.ToLower(ref)] && ref != "$BUILDER" && ref != "${BUILDER}" && ref != "$GO_IMAGE" && ref != "${GO_IMAGE}" {
			if strings.ContainsAny(ref, "$\\") {
				return nil, fmt.Errorf("use a concrete FROM image or ${BUILDER} for %s", ref)
			}
			resolved, err := resolve(ref)
			if err != nil {
				return nil, err
			}
			parts[n] = resolved
		}
		if n+2 < len(parts) && strings.EqualFold(parts[n+1], "AS") {
			stages[strings.ToLower(parts[n+2])] = true
		}
		lines[i] = strings.Join(parts, " ")
	}
	return []byte(strings.Join(lines, "\n")), nil
}
