package stack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// bootstrapCleared runs under both stack locks. A surviving member or stopped
// container is evidence of a previous deployment, even if its labels are gone.
func (r *runtimeState) bootstrapCleared(ctx context.Context, m Manifest, clusters map[string]*clusterRecord) error {
	if !r.changedDaemon && len(clusters) == 0 {
		return nil
	}
	raw, err := docker(ctx, "volume", "ls", "-q")
	if err != nil {
		return err
	}
	volumes := strings.Fields(raw)
	reset := r.changedDaemon
	for _, c := range clusters {
		for member := range c.Volumes {
			if c.Phase != "allocating" && !slices.Contains(volumes, c.volume(member)) {
				reset = true
			}
		}
	}
	if !reset {
		return nil
	}
	blocked := func(name string) error {
		return locale.Errorf("cannot bootstrap a cleared stack: original volumes or daemon missing but resource %s remains; restore the original deployment", "无法按空环境初始化：原卷缺失或引擎已变更，仍有资源 %s，请恢复原部署", name)
	}
	for _, c := range clusters {
		for i := 1; i <= 3; i++ {
			name := c.volume("etcd-" + c.Alias + "-" + strconv.Itoa(i))
			if slices.Contains(volumes, name) {
				return blocked(name)
			}
		}
	}
	for _, args := range [][]string{
		{"volume", "ls", "-q", "--filter", "label=" + ownerLabel + "=" + r.Owner},
		{"ps", "-aq", "--filter", "label=com.docker.compose.project=" + r.Project},
		{"ps", "-aq", "--filter", "label=" + ownerLabel + "=" + r.Owner},
	} {
		found, err := docker(ctx, args...)
		if err != nil {
			return err
		}
		if ids := strings.Fields(found); len(ids) > 0 {
			return blocked(ids[0])
		}
	}
	services, err := planComposeServices(m)
	if err != nil {
		return err
	}
	containers, err := docker(ctx, "ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(containers) {
		alias, projectName := strings.CutPrefix(name, r.Project+"-")
		if (projectName && slices.Contains(services, alias)) || len(r.Resources[name]) != 0 {
			return blocked(name)
		}
	}

	// Other daemons already have separate journals. Keep a copy before replacing
	// records on this daemon, and persist every fresh cluster before allocating volumes.
	if r.Stage != "" {
		backup, err := os.MkdirTemp(r.history, "before-bootstrap-")
		if err != nil {
			return err
		}
		files := []string{"runtime.json"}
		for alias := range clusters {
			files = append(files, "cluster-"+alias+".json")
		}
		for _, name := range files {
			b, err := os.ReadFile(filepath.Join(r.history, name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err = saveFile(filepath.Join(backup, name), b); err != nil {
				return err
			}
		}
	}
	r.progress.report("Bootstrapping cleared stack %s…", "正在重新初始化已清空的 stack %s…", r.Project)
	for name, records := range r.Resources {
		if len(records) != 0 && records[0].Kind == "container" {
			delete(r.Resources, name)
		}
	}
	r.AppliedManifest = Manifest{}
	r.ObservedManifest = Manifest{}
	r.Observer = EtcdRuntime{}
	r.Applied = nil
	r.AppliedResources = nil
	r.Managed = nil
	r.Leases = nil
	r.Services = nil
	r.PendingDev = nil
	r.RemoteConfigInitialized = false
	if err := r.save("preparing deployment"); err != nil {
		return err
	}
	for _, alias := range keys(clusters) {
		c := r.newCluster(alias, m.Backends[alias].Members)
		if err := c.save(r.history); err != nil {
			return err
		}
		clusters[alias] = &c
	}
	return nil
}
