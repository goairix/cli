package stack

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

const ownerLabel = "io.goairix.stack.owner"
const operationLabel = "io.goairix.stack.operation"
const inputLabel = "io.goairix.stack.input"

type resourceRecord struct{ Kind, Name, ID, Operation, Input, Service string }

func resourceLabels(owner string, r resourceRecord) map[string]string {
	return map[string]string{ownerLabel: owner, operationLabel: r.Operation, inputLabel: r.Input}
}
func (r resourceRecord) verify(owner, id string, labels map[string]string) error {
	if id == "" || r.Operation == "" || r.Input == "" || owner == "" || (r.ID != "" && r.ID != id) {
		return fmt.Errorf("%s %s has conflicting resource identity", r.Kind, r.Name)
	}
	for k, v := range resourceLabels(owner, r) {
		if labels[k] != v {
			return fmt.Errorf("%s %s conflicts with ownership record (%s)", r.Kind, r.Name, k)
		}
	}
	return nil
}

type runtimeState struct {
	// The lock can be refreshed before deployment succeeds; dev must use the applied state.
	RemoteConfigInitialized bool `json:",omitempty"`
	// PendingDev survives failed and interrupted activations independently for each service.
	PendingDev                             map[string]bool `json:",omitempty"`
	Networks                               map[string]string
	AppliedResources                       map[string]resourceRecord
	AppliedManifest                        Manifest
	Leases                                 map[string][]registrationEvidence
	Observer                               EtcdRuntime
	ObservedManifest                       Manifest
	Project, Daemon, Owner, Network, Stage string
	Resources                              map[string][]resourceRecord
	Applied                                []string
	Services                               []serviceObservation
	Managed                                map[string]Backend
	root, dir, history, composeOverride    string
	progress                               lifecycleProgress
	changedDaemon                          bool
	mu                                     sync.Mutex
}

type lifecycleProgress struct {
	mu   *sync.Mutex
	lang locale.Language
	out  io.Writer
}

func (p lifecycleProgress) report(en, zh string, args ...any) {
	if p.out != nil {
		if p.mu != nil {
			p.mu.Lock()
			defer p.mu.Unlock()
		}
		// Losing the progress display must not interrupt an ongoing deployment or cleanup.
		_, _ = fmt.Fprintf(p.out, p.lang.Text(en, zh)+"\n", args...)
	}
}

type actualResource struct {
	ID     string
	Labels map[string]string
	State  string
}

func inspectResource(ctx context.Context, kind, name string) (actualResource, error) {
	f := "{{json .ID}} {{json .Labels}}"
	if kind == "container" {
		f = "{{json .Id}} {{json .Config.Labels}} {{json .State.Status}}"
	}
	if kind == "volume" {
		f = "{{json .Name}} {{json .Labels}}"
	}
	raw, err := docker(ctx, kind, "inspect", "--format", f, name)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "no such "+kind) || strings.Contains(msg, "no such object") || strings.Contains(msg, "network "+strings.ToLower(name)+" not found") || strings.Contains(msg, "volume "+strings.ToLower(name)+" not found") {
			return actualResource{}, nil
		}
		return actualResource{}, err
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	var a actualResource
	if err = dec.Decode(&a.ID); err != nil {
		return a, err
	}
	if err = dec.Decode(&a.Labels); err != nil {
		return a, err
	}
	if kind == "container" {
		err = dec.Decode(&a.State)
	}
	return a, err
}
func (r *runtimeState) save(stage string) error {
	// Intermediate resource writes during a targeted reload do not change the stack deployment stage.
	if r.composeOverride == "" {
		r.Stage = stage
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return saveFile(filepath.Join(r.history, "runtime.json"), b)
}

func stackProject(m Manifest) string { return "goairix-" + m.Name }
func readRuntime(ctx context.Context, root string, project string) (*runtimeState, error) {
	return openRuntime(ctx, root, project, false)
}

func openRuntime(ctx context.Context, root, project string, bootstrap bool) (*runtimeState, error) {
	daemon, err := docker(ctx, "info", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	if daemon == "" {
		return nil, errors.New("missing Docker daemon ID")
	}
	prior, e := os.ReadFile(filepath.Join(root, ".goairix", "daemon"))
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	changed := e == nil && string(prior) != daemon
	if changed && !bootstrap {
		return nil, locale.Errorf(
			"Docker daemon changed from %q to %q; reconnect the original daemon, or run stack up --bootstrap for a cleared stack",
			"Docker 引擎已从 %q 变为 %q，请连接原引擎，或在确认已清空后运行 stack up --bootstrap",
			string(prior), daemon,
		)
	}
	dataDir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	if !validName(strings.TrimPrefix(project, "goairix-")) {
		return nil, errors.New("invalid recorded project name")
	}
	r := &runtimeState{
		Project:       project,
		Daemon:        daemon,
		Owner:         digest([]byte(root)),
		Resources:     map[string][]resourceRecord{},
		changedDaemon: changed,
		root:          root,
		dir:           filepath.Join(root, ".goairix"),
		history:       filepath.Join(dataDir, "goairix", "stacks", digest([]byte(daemon)), project),
	}
	return r, nil
}

func (r *runtimeState) load() error {
	b, err := os.ReadFile(filepath.Join(r.history, "runtime.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, daemon, project := r.Owner, r.Daemon, r.Project
	if err = json.Unmarshal(b, r); err != nil {
		return err
	}
	if owner != r.Owner || daemon != r.Daemon || project != r.Project {
		return fmt.Errorf("existing Docker project %s belongs to a different stack or daemon", project)
	}
	if r.PendingDev == nil {
		r.PendingDev = make(map[string]bool)
	}
	if alias, ok := strings.CutPrefix(r.Stage, "dev "); ok && validName(alias) {
		// Older CLI versions recorded a single failed reload in the global stage.
		r.PendingDev[alias] = true
		r.Stage = "applied"
	}
	return nil
}

func runtimeProject(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, ".goairix", "project"))
	if err == nil {
		return strings.TrimSpace(string(b)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	m, err := Load(root)
	return stackProject(m), err
}

func withRuntime(ctx context.Context, root string, bootstrap bool, fn func(*runtimeState) error) error {
	return WithStackLock(ctx, root, func() error {
		real, err := canonicalPath(root)
		if err != nil {
			return err
		}
		project, err := runtimeProject(real)
		if err != nil {
			return err
		}
		r, err := openRuntime(ctx, real, project, bootstrap)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(r.history, 0700); err != nil {
			return err
		}
		return scaffold.WithDirectoryLock(ctx, r.history, func(_ *os.Root) error {
			if err := r.load(); err != nil {
				return err
			}
			if err := r.checkProject(ctx, nil); err != nil {
				return err
			}
			return fn(r)
		})
	})
}

func (r *runtimeState) owned(ctx context.Context, kind, name string) (actualResource, error) {
	a, err := inspectResource(ctx, kind, name)
	if err != nil || a.ID == "" {
		return a, err
	}
	for _, rec := range r.Resources[name] {
		if rec.Kind == kind && rec.verify(r.Owner, a.ID, a.Labels) == nil {
			return a, nil
		}
	}
	return a, fmt.Errorf("%s %s already exists with conflicting identity or owner", kind, name)
}

// A status query can reuse the identities verified during this scan.
func (r *runtimeState) checkProject(ctx context.Context, observed map[[2]string]actualResource) error {
	for _, item := range []struct {
		kind string
		args []string
	}{{"container", []string{"ps", "-a"}}, {"network", []string{"network", "ls"}}} {
		args := append(item.args, "--filter", "label=com.docker.compose.project="+r.Project, "--format", "{{.Names}}")
		if item.kind == "network" {
			args[len(args)-1] = "{{.Name}}"
		}
		raw, err := docker(ctx, args...)
		if err != nil {
			return err
		}
		for _, name := range strings.Fields(raw) {
			a, err := r.owned(ctx, item.kind, name)
			if err != nil {
				return err
			}
			if observed != nil {
				observed[[2]string{item.kind, name}] = a
			}
		}
	}
	return nil
}

func (r *runtimeState) expect(kind, name, input, service string) resourceRecord {
	for _, rec := range r.Resources[name] {
		if rec.Kind == kind && rec.Input == input {
			return rec
		}
	}
	rec := resourceRecord{Kind: kind, Name: name, Operation: rand.Text(), Input: input, Service: service}
	r.Resources[name] = append(r.Resources[name], rec)
	return rec
}
func (r *runtimeState) captured(ctx context.Context, rec resourceRecord) error {
	a, err := inspectResource(ctx, rec.Kind, rec.Name)
	if err != nil {
		return err
	}
	if err := rec.verify(r.Owner, a.ID, a.Labels); err != nil {
		return err
	}
	rec.ID = a.ID
	r.Resources[rec.Name] = []resourceRecord{rec}
	return r.save("created " + rec.Name)
}
func (r *runtimeState) ensureNetwork(ctx context.Context, external bool) error {
	if external {
		a, err := inspectResource(ctx, "network", r.Network)
		if err != nil {
			return err
		}
		if a.ID == "" {
			return fmt.Errorf("external network %s is unavailable", r.Network)
		}
		return nil
	}
	a, err := r.owned(ctx, "network", r.Network)
	if err != nil {
		return err
	}
	rec := r.expect("network", r.Network, digest([]byte(r.Network)), "")
	if err := r.save("creating network " + r.Network); err != nil {
		return err
	}
	if a.ID == "" {
		// A deleted recorded resource receives a new ID only after its absence was proved.
		rec.ID = ""
		r.Resources[rec.Name] = []resourceRecord{rec}
		if err := r.save("creating network " + r.Network); err != nil {
			return err
		}
		args := []string{"network", "create", "--label", "com.docker.compose.project=" + r.Project}
		for k, v := range resourceLabels(r.Owner, rec) {
			args = append(args, "--label", k+"="+v)
		}
		if _, err = docker(ctx, append(args, r.Network)...); err != nil {
			return err
		}
	}
	return r.captured(ctx, rec)
}
func (r *runtimeState) remove(ctx context.Context, name string) error {
	records := r.Resources[name]
	if len(records) == 0 {
		return nil
	}
	rec := records[0]
	a, err := r.owned(ctx, rec.Kind, name)
	if err != nil {
		return err
	}
	if err = r.save("removing " + name); err != nil {
		return err
	}
	if a.ID != "" {
		if rec.Kind == "container" {
			r.progress.report("Stopping container %s…", "正在停止容器 %s…", name)
			if _, err = docker(ctx, "stop", "--time", "20", a.ID); err != nil {
				return err
			}
			if err = r.withdraw(ctx, rec.Service); err != nil {
				return err
			}
		} else if rec.Kind == "network" {
			r.progress.report("Removing network %s…", "正在移除网络 %s…", name)
		}
		if _, err = docker(ctx, rec.Kind, "rm", a.ID); err != nil {
			return err
		}
	}
	if a.ID == "" && rec.Kind == "container" {
		if err := r.withdraw(ctx, rec.Service); err != nil {
			return err
		}
	}
	delete(r.Resources, name)
	return r.save("removed " + name)
}
func (r *runtimeState) stopUnused(ctx context.Context, wanted map[string]bool) error {
	names := keys(r.Resources)
	priority := func(name string) int {
		rec := r.Resources[name][0]
		switch {
		case rec.Kind == "network":
			return 4
		case strings.HasPrefix(rec.Service, "etcd-"):
			return 3
		case rec.Service == "gateway":
			return 2
		case strings.HasPrefix(rec.Service, "ns-"):
			return 1
		}
		return 0
	}
	slices.SortStableFunc(names, func(a, b string) int { return priority(a) - priority(b) })
	for _, n := range names {
		if !wanted[n] {
			if err := r.remove(ctx, n); err != nil {
				return err
			}
		}
	}
	return nil
}

func Up(ctx context.Context, root string, bootstrap bool, lang locale.Language, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	progress := lifecycleProgress{mu: &sync.Mutex{}, lang: lang, out: out}
	progress.report("Preparing stack deployment…", "正在准备部署 stack…")
	return withRuntime(ctx, root, bootstrap, func(r *runtimeState) error {
		r.progress = progress
		err := r.apply(ctx, bootstrap)
		if err != nil {
			return locale.Errorf("stack %s (last completed or pending step %q; inspect stack status): %w",
				"部署环境 %s（最近步骤 %q，可运行 goairix stack status 查看状态）：%w", r.Project, r.Stage, err)
		}
		progress.report("Stack %s deployment complete.", "Stack %s 部署完成。", r.Project)
		return nil
	})
}

func (r *runtimeState) apply(ctx context.Context, bootstrap bool) error {
	m, err := Load(r.root)
	if err != nil {
		return err
	}
	if stackProject(m) != r.Project {
		return errors.New("project identity changed; restore name and run down first")
	}
	r.progress.report("Preparing service sources…", "正在准备服务源码…")
	p, err := prepareServiceSources(ctx, r.root, m)
	if err != nil {
		return err
	}
	if err = privateDir(r.dir); err != nil {
		return err
	}
	if err = saveFile(filepath.Join(r.dir, "project"), []byte(r.Project)); err != nil {
		return err
	}
	clusters, err := r.planClusters(ctx, m, bootstrap)
	if err != nil {
		return err
	}
	if bootstrap {
		if err = r.bootstrapCleared(ctx, m, clusters); err != nil {
			return err
		}
	}
	if err = saveFile(filepath.Join(r.dir, "daemon"), []byte(r.Daemon)); err != nil {
		return err
	}
	r.progress.report("Resolving stack images…", "正在解析 stack 镜像…")
	l, err := lockImages(ctx, r.root, m)
	if err != nil {
		return err
	}
	// Mark the deployment pending before replacing the network or Compose inputs used by stack dev.
	if err = r.save("preparing deployment"); err != nil {
		return err
	}
	external := m.Network != nil && m.Network.External != "" && len(clusters) == 0
	r.Network = r.Project + "-net"
	if external {
		r.Network = m.Network.External
	}
	if len(clusters) > 0 {
		r.progress.report("Preparing etcd-manager images…", "正在准备 etcd-manager 镜像…")
		if err = buildManagerImages(ctx); err != nil {
			return err
		}
	}
	for _, alias := range keys(clusters) {
		if err = initializeManager(ctx, r.dir, l.Builder, m, clusters[alias]); err != nil {
			return fmt.Errorf("initialize etcd-manager %s: %w", alias, err)
		}
	}
	doc, err := r.render(ctx, p, l, clusters)
	if err != nil {
		return err
	}
	if len(doc.Services) == 0 {
		if err = r.stopUnused(ctx, map[string]bool{}); err != nil {
			return err
		}
		r.Applied = nil
		r.AppliedResources = nil
		r.AppliedManifest = Manifest{}
		r.RemoteConfigInitialized = false
		r.Services = nil
		r.Managed = nil
		clear(r.PendingDev)
		return r.save("applied")
	}
	for _, svc := range keys(doc.Services) {
		name := r.Project + "-" + svc
		if _, err = r.owned(ctx, "container", name); err != nil {
			return err
		}
		doc.Services[svc]["container_name"] = name
	}
	if err = r.writeCompose(doc); err != nil {
		return err
	}
	if _, err = r.compose(ctx, "config", "--quiet"); err != nil {
		return err
	}
	if err = r.checkPorts(ctx, p); err != nil {
		return err
	}
	// Build candidates before stopping a healthy service with the same alias.
	var build []string
	for _, k := range keys(doc.Services) {
		if doc.Services[k]["build"] != nil {
			build = append(build, k)
		}
	}
	if len(build) > 0 {
		r.progress.report("Building images for %s…", "正在构建服务镜像 %s…", strings.Join(build, ", "))
		if _, err = r.compose(ctx, append([]string{"build"}, build...)...); err != nil {
			return err
		}
	}
	if err = r.ensureNetwork(ctx, external); err != nil {
		return err
	}
	r.Networks = map[string]string{}
	for _, key := range keys(doc.Networks) {
		name := doc.Networks[key].(map[string]any)["name"].(string)
		net, err := inspectResource(ctx, "network", name)
		if err != nil {
			return err
		}
		if net.ID == "" {
			return fmt.Errorf("required network %s absent", name)
		}
		r.Networks[key] = net.ID
	}
	var helperImage string
	if len(clusters) > 0 {
		for _, b := range m.Backends {
			if b.Mode == "external" {
				runtime, err := etcdRuntimeWithHelper(ctx, m, r.Network, l.Builder, helperImage, nil)
				if err != nil {
					return err
				}
				helperImage = runtime.HelperImage
				if err = VerifyExternalStackEtcd(ctx, r.root, m, runtime); err != nil {
					return err
				}
				break
			}
		}
	}
	if err = r.allocateClusters(ctx, l, clusters); err != nil {
		return err
	}
	newMembers := []string{}
	for _, c := range keys(clusters) {
		for _, member := range keys(clusters[c].Volumes) {
			a, err := r.owned(ctx, "container", r.Project+"-"+member)
			if err != nil {
				return err
			}
			if a.State != "running" {
				newMembers = append(newMembers, r.Project+"-"+member)
			}
			if _, err = r.start(ctx, doc, member); err != nil {
				return err
			}
		}
	}
	managed, err := r.verifyClusters(ctx, m, clusters)
	if err != nil {
		if strings.Contains(err.Error(), "identity mismatch") || strings.Contains(err.Error(), "differs from cluster record") {
			for _, n := range newMembers {
				a, e := r.owned(ctx, "container", n)
				if e == nil && a.ID != "" {
					_, e = docker(ctx, "stop", a.ID)
				}
				err = errors.Join(err, e)
			}
		}
		return err
	}
	// Config repair needs the verified network even when all etcd backends are external.
	r.Managed = managed
	if err = r.save("checking runtime configuration"); err != nil {
		return err
	}
	for _, alias := range keys(clusters) {
		c := clusters[alias]
		for _, role := range []string{"api", "web"} {
			if _, err = r.start(ctx, doc, "manager-"+alias+"-"+role); err != nil {
				return err
			}
		}
		r.progress.report("Waiting for etcd-manager %s to be ready…", "正在等待 etcd 管理端 %s 就绪…", alias)
		if err = waitManagerReady(ctx, l.Builder, r.Resources[r.Project+"-manager-"+alias+"-api"][0].ID, r.Resources[r.Project+"-manager-"+alias+"-web"][0].ID); err != nil {
			return fmt.Errorf("etcd-manager %s: %w", alias, err)
		}
		if !c.ManagerInitialized {
			c.ManagerInitialized = true
			if err = c.save(r.history); err != nil {
				return err
			}
		}
	}
	r.progress.report("Checking runtime configuration…", "正在检查运行配置…")
	observer, err := prepareStackRuntimeWithHelper(ctx, r.root, p, r.Network, l.Builder, helperImage, managed)
	if err != nil {
		return err
	}
	if len(m.Backends) > 0 {
		r.Observer = observer
	}
	if _, ok := doc.Services["gateway"]; ok && m.Gateway != nil && m.Gateway.Mode == "managed" {
		if err = r.startGateway(ctx, doc, l.Builder); err != nil {
			return err
		}
	}
	r.Services = observations(p)
	r.ObservedManifest = m
	if err := r.startBusinessServices(ctx, doc, p, l); err != nil {
		return err
	}
	wanted := map[string]bool{}
	if !external {
		wanted[r.Network] = true
	}
	for k := range doc.Services {
		wanted[r.Project+"-"+k] = true
	}
	if err = r.stopUnused(ctx, wanted); err != nil {
		return err
	}
	r.Applied = keys(wanted)
	r.AppliedManifest = m
	r.RemoteConfigInitialized = true
	r.AppliedResources = map[string]resourceRecord{}
	for k := range wanted {
		r.AppliedResources[k] = r.Resources[k][0]
	}
	for svc := range doc.Services {
		doc.Services[svc]["labels"] = resourceLabels(r.Owner, r.Resources[r.Project+"-"+svc][0])
	}
	if err = r.writeCompose(doc); err != nil {
		return err
	}
	r.Services = observations(p)
	clear(r.PendingDev)
	return r.save("applied")
}

func (r *runtimeState) startGateway(ctx context.Context, doc *composeFile, builder string) error {
	if _, err := r.start(ctx, doc, "gateway"); err != nil {
		return err
	}
	r.progress.report("Waiting for gateway to be ready…", "正在等待网关就绪…")
	return waitListening(ctx, r.Observer.HelperImage, builder, r.Resources[r.Project+"-gateway"][0].ID, serviceObservation{Alias: "gateway", HTTP: 8080})
}

type startedBusiness struct {
	service *ServicePlan
	id      string
	nsID    string
	obs     serviceObservation
}

func (r *runtimeState) launchBusiness(ctx context.Context, doc *composeFile, p Plan, s *ServicePlan, l imageLock) (startedBusiness, error) {
	var err error
	nsID := ""
	if dynamicPublisher(p.Manifest, *s) {
		nsID, err = r.admitPublisher(ctx, doc, p, s, l)
		if err != nil {
			return startedBusiness{}, err
		}
	}
	if _, err = r.start(ctx, doc, s.Alias); err != nil {
		return startedBusiness{}, err
	}
	id := r.Resources[r.Project+"-"+s.Alias][0].ID
	obs := observations(Plan{Manifest: p.Manifest, Services: []ServicePlan{*s}})[0]
	return startedBusiness{service: s, id: id, nsID: nsID, obs: obs}, nil
}

func (r *runtimeState) awaitBusiness(ctx context.Context, p Plan, launched startedBusiness, l imageLock) error {
	r.progress.report("Checking readiness of %s…", "正在检查服务 %s 是否就绪…", launched.service.Alias)
	if err := waitListening(ctx, r.Observer.HelperImage, l.Builder, launched.id, launched.obs); err != nil {
		return err
	}
	if err := waitStackPublisher(ctx, r.root, p, *launched.service, r.Network, l.Builder, launched.nsID); err != nil {
		return err
	}
	return r.captureRegistrations(ctx, p.Manifest, launched.obs, launched.id)
}

// startBusiness uses the same listener and registration checks for deployment and local reloads.
func (r *runtimeState) startBusiness(ctx context.Context, doc *composeFile, p Plan, s *ServicePlan, l imageLock) error {
	launched, err := r.launchBusiness(ctx, doc, p, s, l)
	if err != nil {
		return err
	}
	return r.awaitBusiness(ctx, p, launched, l)
}

const maxConcurrentServiceChecks = 4

// startBusinessServices launches containers serially (to serialize compose.yaml and runtime.json updates)
// and then awaits listener readiness and registry publication concurrently with bounded parallelism.
func (r *runtimeState) startBusinessServices(ctx context.Context, doc *composeFile, p Plan, l imageLock) error {
	if len(p.Services) == 0 {
		return nil
	}
	if len(p.Services) == 1 {
		return r.startBusiness(ctx, doc, p, &p.Services[0], l)
	}
	launched := make([]startedBusiness, 0, len(p.Services))
	for i := range p.Services {
		item, err := r.launchBusiness(ctx, doc, p, &p.Services[i], l)
		if err != nil {
			return err
		}
		launched = append(launched, item)
	}
	return runBounded(ctx, maxConcurrentServiceChecks, len(launched), func(ctx context.Context, i int) error {
		return r.awaitBusiness(ctx, p, launched[i], l)
	})
}

func runBounded(ctx context.Context, limit, total int, fn func(context.Context, int) error) error {
	if total == 0 {
		return nil
	}
	if limit <= 0 || limit > total {
		limit = total
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var firstErr error
	var errOnce sync.Once
	fail := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i := range total {
		select {
		case sem <- struct{}{}:
		case <-runCtx.Done():
			fail(runCtx.Err())
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(runCtx, idx); err != nil {
				fail(err)
			}
		}(i)
	}
	wg.Wait()
	return firstErr
}

func (r *runtimeState) admitPublisher(ctx context.Context, doc *composeFile, p Plan, s *ServicePlan, l imageLock) (string, error) {
	builder := l.Builder
	if err := checkStackPool(ctx, r.root, p, *s, builder); err != nil {
		return "", err
	}
	ns := "ns-" + s.Alias
	name := r.Project + "-" + s.Alias
	holder, err := r.owned(ctx, "container", r.Project+"-"+ns)
	if err != nil {
		return "", err
	}
	desired, err := r.serviceInput(ctx, doc.Services[ns])
	if err != nil {
		return "", err
	}
	if holder.ID != "" && holder.Labels[inputLabel] != desired {
		if err = r.remove(ctx, name); err != nil {
			return "", err
		}
	}
	if _, err = r.start(ctx, doc, ns); err != nil {
		return "", err
	}
	id := r.Resources[r.Project+"-"+ns][0].ID
	if _, err = pinStackAddress(ctx, p, s, r.Network, id); err != nil {
		return "", err
	}
	body, err := renderBusiness(r.root, r.dir, r.Owner, l, *s, p.Manifest.Services)
	if err != nil {
		return "", err
	}
	delete(body, "ports")
	body["network_mode"] = "container:" + id
	body["container_name"] = name
	doc.Services[s.Alias] = body
	desired, err = r.serviceInput(ctx, body)
	if err != nil {
		return "", err
	}
	old, err := r.owned(ctx, "container", name)
	if err != nil {
		return "", err
	}
	reused := old.State == "running" && old.Labels[inputLabel] == desired
	if old.ID != "" && !reused {
		if err = r.remove(ctx, name); err != nil {
			return "", err
		}
	}
	return id, admitStackService(ctx, r.root, p, s, r.Network, builder, id, reused)
}

func (r *runtimeState) serviceInput(ctx context.Context, body map[string]any) (string, error) {
	image, ok := body["image"].(string)
	if !ok {
		return "", errors.New("runtime service needs an explicit image")
	}
	format := "{{.Id}}"
	if body["build"] != nil {
		// BuildKit can change the provenance digest on a cached build with identical runtime contents.
		format = "{{.Os}}/{{.Architecture}} {{json .RootFS}} {{json .Config}}"
	}
	id, err := docker(ctx, "image", "inspect", "--format", format, image)
	if err != nil {
		return "", err
	}
	networks := map[string]string{"default": r.Networks["default"]}
	if extra, ok := body["networks"].(map[string]any); ok {
		for key := range extra {
			networks[key] = r.Networks[key]
		}
	}
	var inputs []any
	inputs = append(inputs, networks)
	if mounts, ok := body["volumes"].([]string); ok {
		for i, mount := range mounts {
			raw := strings.TrimSuffix(mount, ":ro")
			cut := strings.LastIndexByte(raw, ':')
			if cut < 0 {
				continue
			}
			path := raw[:cut]
			if !filepath.IsAbs(path) || filepath.Dir(path) == r.dir {
				continue
			}
			// Immutable bind sources keep a running consumer on the trust material that passed preflight.
			data, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			staged, err := immutableConfig(r.dir, "mount", data)
			if err != nil {
				return "", err
			}
			mounts[i] = staged + mount[len(path):]
		}
	}
	if env, ok := body["environment"].(map[string]string); ok {
		for _, k := range keys(env) {
			v := env[k]
			if strings.HasPrefix(v, "${") && strings.HasSuffix(v, ":?}") && validEnvName.MatchString(v[2:len(v)-3]) {
				input := os.Getenv(v[2 : len(v)-3])
				if input == "" {
					return "", fmt.Errorf("environment variable %s is required", v[2:len(v)-3])
				}
				inputs = append(inputs, input)
			}
		}
	}
	if files, ok := body["env_file"].([]any); ok {
		for _, file := range files {
			path := file.(map[string]any)["path"].(string)
			data, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			inputs = append(inputs, digest(data))
		}
	}
	return objectDigest([]any{body, id, inputs}), nil
}

func (r *runtimeState) start(ctx context.Context, doc *composeFile, service string) (bool, error) {
	body := doc.Services[service]
	delete(body, "labels")
	input, err := r.serviceInput(ctx, body)
	if err != nil {
		return false, err
	}
	name := r.Project + "-" + service
	actual, err := r.owned(ctx, "container", name)
	if err != nil {
		return false, err
	}
	rec := r.expect("container", name, input, service)
	if actual.ID != "" && rec.verify(r.Owner, actual.ID, actual.Labels) == nil {
		if actual.State != "running" {
			r.progress.report("Starting container %s…", "正在启动容器 %s…", name)
			if _, err := docker(ctx, "start", actual.ID); err != nil {
				return false, err
			}
		} else {
			r.progress.report("Reusing running container %s.", "复用运行中的容器 %s。", name)
		}
		return true, r.captured(ctx, rec)
	}
	if rec.ID != "" {
		rec.ID = ""
		r.Resources[name] = append(r.Resources[name], rec)
	}
	if err := r.save("creating " + name); err != nil {
		return false, err
	}
	if actual.ID != "" {
		r.progress.report("Replacing container %s…", "正在替换容器 %s…", name)
		if _, err = docker(ctx, "stop", "--time", "20", actual.ID); err != nil {
			return false, err
		}
		if err = r.withdraw(ctx, service); err != nil {
			return false, err
		}
		if _, err = docker(ctx, "container", "rm", actual.ID); err != nil {
			return false, err
		}
	} else {
		r.progress.report("Starting container %s…", "正在启动容器 %s…", name)
	}
	body["labels"] = resourceLabels(r.Owner, rec)
	if err = r.writeCompose(doc); err != nil {
		return false, err
	}
	if _, err = r.compose(ctx, "up", "--no-start", "--no-recreate", "--no-deps", "--no-build", "--pull", "never", service); err != nil {
		return false, err
	}
	// Start by immutable ID only after Compose has created the candidate.
	candidate, err := inspectResource(ctx, "container", name)
	if err != nil {
		return false, err
	}
	if err = rec.verify(r.Owner, candidate.ID, candidate.Labels); err != nil {
		return false, err
	}
	if _, err = docker(ctx, "start", candidate.ID); err != nil {
		return false, err
	}
	return false, r.captured(ctx, rec)
}

func Down(ctx context.Context, root string, lang locale.Language, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	progress := lifecycleProgress{mu: &sync.Mutex{}, lang: lang, out: out}
	progress.report("Preparing to stop stack…", "正在准备停止 stack…")
	return withRuntime(ctx, root, false, func(r *runtimeState) error {
		r.progress = progress
		if err := r.stopUnused(ctx, map[string]bool{}); err != nil {
			return err
		}
		if len(r.Applied) == 0 && r.Stage == "" {
			progress.report("No resources to stop for stack %s.", "Stack %s 没有需要停止的资源。", r.Project)
			return nil
		}
		r.Applied = nil
		r.AppliedResources = nil
		r.AppliedManifest = Manifest{}
		r.RemoteConfigInitialized = false
		r.Services = nil
		clear(r.PendingDev)
		if err := r.save("stopped"); err != nil {
			return err
		}
		progress.report("Stack %s stopped.", "Stack %s 已停止。", r.Project)
		return nil
	})
}

func (r *runtimeState) checkPorts(ctx context.Context, p Plan) error {
	used := map[string]string{}
	check := func(service, addr string) error {
		if addr == "" {
			return nil
		}
		if previous := used[addr]; previous != "" {
			return fmt.Errorf("port %s claimed by %s and %s", addr, previous, service)
		}
		used[addr] = service
		a, err := r.owned(ctx, "container", r.Project+"-"+service)
		if err != nil {
			return err
		}
		if a.ID != "" && a.State == "running" {
			raw, err := docker(ctx, "container", "port", a.ID)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(raw, "\n") {
				if strings.HasSuffix(line, " -> "+addr) {
					return nil
				}
			}
		}
		// A remote daemon binds its own interfaces. Docker validates those on creation.
		if os.Getenv("DOCKER_HOST") != "" && !strings.HasPrefix(os.Getenv("DOCKER_HOST"), "unix:") {
			return nil
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("host port %s for %s: %w", addr, service, err)
		}
		return ln.Close()
	}
	for _, s := range p.Services {
		if s.Binding.HTTP != nil {
			alias := s.Alias
			if dynamicPublisher(p.Manifest, s) {
				alias = "ns-" + alias
			}
			if err := check(alias, s.Binding.HTTP.Publish); err != nil {
				return err
			}
		}
	}
	if g := p.Manifest.Gateway; g != nil && g.Mode == "managed" {
		return check("gateway", g.Listen)
	}
	return nil
}

func RuntimeInputs(ctx context.Context, root string) (network, builder string, managed map[string]Backend, err error) {
	root, err = canonicalPath(root)
	if err != nil {
		return
	}
	project, e := runtimeProject(root)
	if e != nil {
		err = e
		return
	}
	r, e := readRuntime(ctx, root, project)
	if e != nil {
		err = e
		return
	}
	if err = r.load(); err != nil {
		return
	}
	if r.Network == "" {
		err = errors.New("no applied network; run stack up first")
		return
	}
	a, e := inspectResource(ctx, "network", r.Network)
	if e != nil {
		err = e
		return
	}
	if a.ID == "" {
		err = errors.New("applied stack network unavailable")
		return
	}
	if len(r.Resources[r.Network]) > 0 {
		if _, err = r.owned(ctx, "network", r.Network); err != nil {
			return
		}
	}
	m, e := Load(root)
	if e != nil {
		err = e
		return
	}
	l, e := lockImages(ctx, root, m)
	if e != nil {
		err = e
		return
	}
	return r.Network, l.Builder, r.Managed, nil
}
