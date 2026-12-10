package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type composeFile struct {
	previous *composeSnapshot
	Name     string                    `yaml:"name"`
	Services map[string]map[string]any `yaml:"services"`
	Networks map[string]any            `yaml:"networks"`
	Volumes  map[string]any            `yaml:"volumes,omitempty"`
}

func privateDir(path string) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if err := mkdirPrivateAt(parent, filepath.Base(path)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkPrivateDir(path, fi)
}

func immutableConfig(dir, alias string, data []byte) (string, error) {
	path := filepath.Join(dir, alias+"-"+digest(data)+".yaml")
	if err := saveFile(path, data); err != nil {
		return "", err
	}
	return path, os.Chmod(path, 0444)
}

const buildExclusions = `
**/.git
**/.goairix.local.mk
**/.env
**/.env.*
**/*.env
**/*.env.*
**/.netrc
**/.npmrc
**/.docker
**/.ssh
**/.aws
**/.config/gcloud
**/*.pem
**/*.key
**/*.p12
**/*.pfx
**/id_rsa*
**/id_ed25519*
**/local
**/secrets
**/configs
`

// The pinned Dockerfile ships a sample config. Compose mounts the real file at this path.
var gatewaySampleCopy = regexp.MustCompile(`(?im)^[\t ]*COPY[\t ]+(?:\./)?gateway\.yaml[\t ]+/etc/gateway/gateway\.yaml[\t ]*\r?$`)

func writeRecipe(dir string, s ServicePlan, lock imageLock, envRules []string, managedGateway bool) (map[string]any, error) {
	if err := checkLocalModules(s.Path); err != nil {
		return nil, err
	}
	recipe := serviceRecipe
	file := ".dockerignore"
	if b := s.Binding.Build; b != nil {
		if !filepath.IsLocal(b.Dockerfile) {
			return nil, errors.New("dockerfile must be inside service context")
		}
		root, err := os.OpenRoot(s.Path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		recipe, err = root.ReadFile(b.Dockerfile)
		if err != nil {
			return nil, err
		}
		recipe, err = pinRecipe(recipe, func(ref string) (string, error) {
			v := lock.Custom[ref]
			if !lockedDigest.MatchString(v) {
				return "", fmt.Errorf("missing locked digest for build image %s", ref)
			}
			return v, nil
		})
		if err != nil {
			return nil, err
		}
		if _, err := root.Stat(b.Dockerfile + ".dockerignore"); err == nil {
			file = b.Dockerfile + ".dockerignore"
		}
	}
	ignores, err := os.ReadFile(filepath.Join(s.Path, file))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ignores = append(ignores, buildExclusions...)
	if managedGateway {
		recipe = gatewaySampleCopy.ReplaceAll(recipe, nil)
		// Docker matches archive names case-sensitively, even on a case-insensitive checkout.
		ignores = append(ignores, "[gG][aA][tT][eE][wW][aA][yY].[yY][aA][mM][lL]\n"...)
	}
	if b := s.Binding.ConfigFile; b != "" {
		if strings.ContainsAny(b, "\r\n!*?[]") {
			return nil, errors.New("unsupported config filename in build exclusion")
		}
		ignores = append(ignores, b+"\n"...)
	}
	for _, rule := range envRules {
		ignores = append(ignores, rule+"\n"...)
	}
	path := filepath.Join(dir, s.Alias+".Dockerfile")
	if err = saveFile(path, recipe); err != nil {
		return nil, err
	}
	if err = saveFile(path+".dockerignore", ignores); err != nil {
		return nil, err
	}
	args := map[string]string{"BUILDER": lock.Builder}
	if strings.Contains(string(recipe), "$GO_IMAGE") || strings.Contains(string(recipe), "${GO_IMAGE}") {
		args["GO_IMAGE"] = lock.Builder
	}
	return map[string]any{"context": s.Path, "dockerfile": path, "args": args}, nil
}

func dynamicPublisher(m Manifest, s ServicePlan) bool {
	return m.Gateway != nil && m.Gateway.Mode == "external" && m.Gateway.Discovery == "registry" && s.Binding.HTTP != nil && s.Binding.HTTP.Route != nil
}

const configStatusDir = "/run/goairix-status"
const configStatusFile = configStatusDir + "/config.json"

func (s *ServicePlan) mountConfigStatus(dir, alias string) error {
	if s.Environment["GOAIRIX_CONFIG_STATUS_FILE"] != configStatusFile {
		return nil
	}
	path := filepath.Join(dir, "status-"+alias)
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected status directory at %s", path)
	}
	// The private stack directory encloses the mount. Allow any container UID to replace its own receipt.
	if err := os.Chmod(path, 0777); err != nil {
		return err
	}
	s.Volumes = append(s.Volumes, path+":"+configStatusDir)
	return nil
}

func renderBusiness(root, dir, owner string, lock imageLock, s ServicePlan, services map[string]Service) (map[string]any, error) {
	envRules, err := buildEnvRules(root, s.Path, services)
	if err != nil {
		return nil, err
	}
	build, err := writeRecipe(dir, s, lock, envRules, false)
	if err != nil {
		return nil, err
	}
	build["labels"] = map[string]string{ownerLabel: owner}
	cfg, err := immutableConfig(dir, s.Alias, s.mountedConfig())
	if err != nil {
		return nil, err
	}
	if err := s.mountConfigStatus(dir, s.Alias); err != nil {
		return nil, err
	}
	volumes := []string{cfg + ":/run/goairix/config.yaml:ro"}
	volumes = append(volumes, s.Volumes...)
	out := map[string]any{"image": "goairix-local/" + owner[:20] + "-" + s.Alias, "build": build, "command": []string{"-config", "/run/goairix/config.yaml"}, "volumes": volumes}
	if s.Environment != nil {
		out["environment"] = s.Environment
	}
	if s.Binding.EnvFile != "" {
		if !filepath.IsLocal(s.Binding.EnvFile) {
			return nil, errors.New("envFile must be in stack directory")
		}
		path := filepath.Join(root, s.Binding.EnvFile)
		// Resolve inside an anchored stack root before handing the path to Compose.
		f, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		if _, err = regularFile(f, s.Binding.EnvFile); err != nil {
			return nil, err
		}
		out["env_file"] = []any{map[string]any{"path": path, "format": "raw"}}
	}
	if s.Binding.HTTP != nil && s.Binding.HTTP.Publish != "" {
		host, port, err := net.SplitHostPort(s.Binding.HTTP.Publish)
		if err != nil {
			return nil, err
		}
		out["ports"] = []any{map[string]any{"host_ip": host, "published": port, "target": s.HTTPPort}}
	}
	return out, nil
}

func (r *runtimeState) render(ctx context.Context, p Plan, l imageLock, clusters map[string]*clusterRecord) (*composeFile, error) {
	doc := &composeFile{Name: r.Project, Services: map[string]map[string]any{}, Networks: map[string]any{"default": map[string]any{"name": r.Network, "external": true}}, Volumes: map[string]any{}}
	for _, c := range clusters {
		c.compose(doc, l.Etcd)
		if err := r.addManager(doc, p.Manifest, c.Alias); err != nil {
			return nil, err
		}
	}
	if g := p.Manifest.Gateway; g != nil && g.Mode == "managed" {
		if err := r.renderGateway(p, doc.Services, l); err != nil {
			return nil, err
		}
	}
	for _, s := range p.Services {
		if err := r.renderService(doc, p.Manifest, s, l); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

func (r *runtimeState) renderService(doc *composeFile, m Manifest, s ServicePlan, l imageLock) error {
	if _, ok := doc.Services[s.Alias]; ok {
		return fmt.Errorf("reserved service alias %s", s.Alias)
	}
	b, err := renderBusiness(r.root, r.dir, r.Owner, l, s, m.Services)
	if err != nil {
		return fmt.Errorf("%s build: %w", s.Alias, err)
	}
	if dynamicPublisher(m, s) {
		key := "ns-" + s.Alias
		if _, ok := m.Services[key]; ok {
			return fmt.Errorf("namespace holder alias conflict: %s", key)
		}
		holder := map[string]any{"image": l.Builder, "command": []string{"sleep", "infinity"}}
		if ports, ok := b["ports"]; ok {
			holder["ports"] = ports
			delete(b, "ports")
		}
		netAliases := map[string]any{"aliases": []string{s.Alias}}
		networks := map[string]any{"default": netAliases}
		if ext := m.Network.External; ext != r.Network {
			doc.Networks["edge"] = map[string]any{"name": ext, "external": true}
			networks["edge"] = netAliases
		}
		holder["networks"] = networks
		doc.Services[key] = holder
		b["network_mode"] = "service:" + key
	}
	doc.Services[s.Alias] = b
	return nil
}

func (r *runtimeState) composePath() string {
	if r.composeOverride != "" {
		return r.composeOverride
	}
	return filepath.Join(r.dir, "compose.yaml")
}

func (r *runtimeState) compose(ctx context.Context, args ...string) (string, error) {
	cmd := []string{"compose", "--env-file", os.DevNull, "--project-directory", r.dir, "--project-name", r.Project, "--file", r.composePath()}
	if r.composeOverride != "" {
		// A scoped Compose project shares its name with the running stack.
		return dockerEnv(ctx, []string{"COMPOSE_REMOVE_ORPHANS=false", "COMPOSE_IGNORE_ORPHANS=true"}, append(cmd, args...)...)
	}
	return docker(ctx, append(cmd, args...)...)
}

func (r *runtimeState) writeCompose(doc *composeFile) error {
	var node yaml.Node
	if err := node.Encode(doc); err != nil {
		return err
	}
	var escape func(*yaml.Node, bool)
	escape = func(n *yaml.Node, env bool) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i < len(n.Content); i += 2 {
				v := n.Content[i+1]
				if env && strings.HasPrefix(v.Value, "${") && strings.HasSuffix(v.Value, ":?}") && validEnvName.MatchString(v.Value[2:len(v.Value)-3]) {
					continue
				}
				escape(v, n.Content[i].Value == "environment")
			}
		} else if n.Kind == yaml.ScalarNode {
			n.Value = strings.ReplaceAll(n.Value, "$", "$$")
		} else {
			for _, child := range n.Content {
				escape(child, false)
			}
		}
	}
	escape(&node, false)
	var document any = &node
	if doc.previous != nil {
		var changes composeSnapshot
		if err := node.Decode(&changes); err != nil {
			return err
		}
		for name, service := range changes.Services {
			if _, ok := doc.previous.Services[name]; !ok {
				return fmt.Errorf("service %s missing from applied Compose file", name)
			}
			doc.previous.Services[name] = service
		}
		document = doc.previous
	}
	b, err := yaml.Marshal(document)
	if err != nil {
		return err
	}
	return saveFile(r.composePath(), b)
}

func objectDigest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return digest(b)
}
