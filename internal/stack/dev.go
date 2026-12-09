package stack

import (
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

// Keep unrelated Compose entries in their already-escaped form when recording a successful reload.
type composeSnapshot struct {
	Services map[string]yaml.Node `yaml:"services"`
	Other    map[string]yaml.Node `yaml:",inline"`
}

func (r *runtimeState) devCompose(alias string) (*composeFile, error) {
	b, err := os.ReadFile(r.composePath())
	if err != nil {
		return nil, err
	}
	var previous composeSnapshot
	if err := yaml.Unmarshal(b, &previous); err != nil {
		return nil, err
	}
	if _, ok := previous.Services[alias]; !ok {
		return nil, fmt.Errorf("service %s missing from applied Compose file", alias)
	}
	return &composeFile{
		Name:     r.Project,
		previous: &previous,
		Services: map[string]map[string]any{},
		Networks: map[string]any{"default": map[string]any{"name": r.Network, "external": true}},
	}, nil
}

// Dev applies the selected working tree once. Only an explicit invocation starts a build.
func Dev(ctx context.Context, root, alias string, lang locale.Language, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	err := withRuntime(ctx, root, false, func(r *runtimeState) error {
		return r.reloadDev(ctx, alias, lang, out)
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, lang.Text("Applied service %s\n", "已应用服务 %s\n"), alias)
	return err
}

func (r *runtimeState) reloadDev(ctx context.Context, alias string, lang locale.Language, out io.Writer) error {
	m, err := Load(r.root)
	if err != nil {
		return err
	}
	gateway := alias == "gateway" && m.Gateway != nil && m.Gateway.Mode == "managed"
	binding, ok := m.Services[alias]
	if !gateway && !ok {
		return locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", alias)
	}
	i := slices.IndexFunc(r.Services, func(o serviceObservation) bool { return o.Alias == alias })
	if (!gateway && i < 0) || r.Stage != "applied" || !reflect.DeepEqual(m, r.AppliedManifest) {
		return locale.Errorf("apply the stack manifest with stack up before running stack dev %s", "请先用 stack up 部署当前清单，再运行 stack dev %s", alias)
	}
	if !r.RemoteConfigInitialized && (binding.ConfigKey != "" || gateway && m.Gateway.ConfigFrom.Type == "etcd") {
		return locale.Errorf("run stack up to initialize full remote configuration before reloading %s", "请先运行 stack up 初始化完整远程配置，再重载 %s", alias)
	}
	var lock imageLock
	if exists, err := readPlanLock(r.root, &lock); err != nil {
		return err
	} else if !exists {
		return locale.Errorf("missing image lock; run stack up first", "缺少镜像锁文件，请先运行 stack up")
	}

	doc, err := r.devCompose(alias)
	if err != nil {
		return err
	}
	// Build only the target; keep every unrelated entry exactly as it was deployed.
	previous := doc.previous
	doc.previous = nil
	p := Plan{Manifest: m}
	if gateway {
		p.gateway, err = resolveGateway(r.root, m.Gateway, nil)
		if err != nil {
			return err
		}
		// Gateway upstreams must describe running instances, even if their working trees have changed.
		for _, o := range r.Services {
			var deployed struct{ Environment map[string]string }
			node := previous.Services[o.Alias]
			if err := node.Decode(&deployed); err != nil {
				return err
			}
			name := deployed.Environment["APP_NAME"]
			if name == "" {
				return fmt.Errorf("missing deployed service identity for %s; run stack up", o.Alias)
			}
			p.Services = append(p.Services, ServicePlan{Alias: o.Alias, Name: name, HTTPPort: o.HTTP, Binding: m.Services[o.Alias]})
		}
		err = r.renderGateway(p, doc.Services, lock)
	} else {
		s, err := resolveService(r.root, alias, binding, m)
		if err != nil {
			return err
		}
		if err := checkDevTopology(previous.Services[alias], m, s, r.Services[i]); err != nil {
			return err
		}
		p.Services = []ServicePlan{s}
		if err := r.renderService(doc, m, s, lock); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	if err := r.checkDevNetworks(ctx, doc); err != nil {
		return err
	}
	for name, body := range doc.Services {
		body["container_name"] = r.Project + "-" + name
	}
	file, err := os.CreateTemp(r.dir, "compose-dev-*.yaml")
	if err != nil {
		return err
	}
	r.composeOverride = file.Name()
	defer func() { _ = os.Remove(file.Name()) }()
	if err := file.Close(); err != nil {
		return err
	}
	if err := r.writeCompose(doc); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, lang.Text("Building %s…\n", "正在构建 %s…\n"), alias); err != nil {
		return err
	}
	if _, err := r.compose(ctx, "build", alias); err != nil {
		return err
	}
	// Recheck only this reader after the build, while the previous instance can still serve.
	var remote remoteConfig
	switch {
	case gateway && m.Gateway.ConfigFrom.Type == "etcd":
		remote = p.remoteGateway()
	case !gateway && binding.ConfigKey != "":
		remote = p.Services[0].remoteConfig(m.ConfigCenter)
	}
	if remote.request.Key != "" {
		reader, err := remote.reader(r.root, m, r.Observer)
		if err != nil {
			return err
		}
		if _, err := remote.inspect(ctx, reader, true); err != nil {
			return err
		}
	}
	// Persist before replacing any container. Only a successful activation clears this alias.
	r.PendingDev[alias] = true
	if err := r.save("applied"); err != nil {
		return err
	}
	if gateway {
		err = r.startGateway(ctx, doc, lock.Builder)
	} else {
		err = r.startBusiness(ctx, doc, p, &p.Services[0], lock)
	}
	if err != nil {
		return err
	}
	r.composeOverride = ""
	doc.previous = previous
	for name, body := range doc.Services {
		key := r.Project + "-" + name
		record := r.Resources[key][0]
		r.AppliedResources[key] = record
		body["labels"] = resourceLabels(r.Owner, record)
	}
	if err := r.writeCompose(doc); err != nil {
		return err
	}
	if !gateway {
		r.Services[i] = observations(p)[0]
	}
	delete(r.PendingDev, alias)
	return r.save("applied")
}

// Confirm Compose will attach the service to the networks recorded by the last deployment.
func (r *runtimeState) checkDevNetworks(ctx context.Context, doc *composeFile) error {
	for _, key := range keys(doc.Networks) {
		name := doc.Networks[key].(map[string]any)["name"].(string)
		actual, err := inspectResource(ctx, "network", name)
		if err != nil {
			return err
		}
		if actual.ID == "" || actual.ID != r.Networks[key] {
			return locale.Errorf("Docker network %s changed; run stack up", "Docker 网络 %s 已变更，请运行 stack up", name)
		}
	}
	return nil
}

func checkDevTopology(node yaml.Node, m Manifest, s ServicePlan, previous serviceObservation) error {
	var body struct{ Environment map[string]string }
	if err := node.Decode(&body); err != nil {
		return err
	}
	// Routes and upstreams derived from these fields belong to the deployed gateway.
	if body.Environment["APP_NAME"] != s.Name || (m.Gateway != nil && m.Gateway.Mode == "managed" && m.Gateway.Discovery == "static" &&
		s.Binding.HTTP != nil && s.Binding.HTTP.Route != nil && previous.HTTP != s.HTTPPort) {
		return locale.Errorf("service identity or static gateway upstream changed; use stack up", "服务标识或静态网关上游发生变化，请运行 stack up")
	}
	return nil
}
