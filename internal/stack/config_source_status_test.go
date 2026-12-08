package stack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestStatusUsesOwnedContainerStartupSources(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeTestFile(t, filepath.Join(root, ".goairix", "project"), "goairix-demo")
	bin := t.TempDir()
	script := `#!/bin/sh
case "$1 $2" in
  "info --format") echo daemon ;;
  "ps -a") echo goairix-demo-shop ;;
  "network ls") ;;
  "container inspect")
    case "$5" in
      goairix-demo-*) echo "$5" >> "$INSPECT_LOG"; printf '"%s" %s "running"\n' "${5#goairix-demo-}" "$LABELS" ;;
      gateway) printf '"CONFIG_CENTER_TYPE=etcd"\n"CONFIG_CENTER_ETCD_KEY=/live/edge"\n"GATEWAY_DISCOVERY_TYPE=static"\n"mount=/host/bootstrap.yaml"\n' ;;
      shop) printf '"mount=/host/shop.yaml"\n' ;;
      unavailable) echo 'sensitive diagnostic' >&2; exit 1 ;;
      *) exit 2 ;;
    esac ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	log := filepath.Join(root, "inspect.log")
	t.Setenv("INSPECT_LOG", log)
	r, err := readRuntime(t.Context(), root, "goairix-demo")
	if err != nil {
		t.Fatal(err)
	}
	r.Services = []serviceObservation{{Alias: "shop"}, {Alias: "unavailable"}}
	r.AppliedManifest = Manifest{Gateway: &Gateway{Mode: "managed", Discovery: "registry", ConfigFrom: ConfigFrom{Type: "file"}}, Services: map[string]Service{"shop": {ConfigKey: "/stale/shop"}}}
	for _, alias := range []string{"gateway", "shop", "unavailable"} {
		name := r.Project + "-" + alias
		rec := resourceRecord{Kind: "container", Name: name, ID: alias, Operation: "op", Input: "digest", Service: alias}
		r.Resources[name] = []resourceRecord{rec}
		labels, err := json.Marshal(resourceLabels(r.Owner, rec))
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("LABELS", string(labels))
	}
	if err := os.MkdirAll(r.history, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.save("applied"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		lang locale.Language
		want []string
	}{
		{locale.English, []string{"etcd key", "/live/edge", "upstream discovery: static", "mounted file", "/host/shop.yaml", "/run/goairix/config.yaml", "configuration source: unavailable"}},
		{locale.Chinese, []string{"etcd 键", "/live/edge", "上游发现：static", "挂载文件", "/host/shop.yaml", "/run/goairix/config.yaml", "配置来源：无法确认"}},
	} {
		var buf strings.Builder
		err := Status(t.Context(), root, tc.lang, &buf)
		got := buf.String()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %s", want, got)
			}
		}
		for _, leak := range []string{"adoption unverified", "生效情况尚未验证", "sensitive diagnostic", "/stale/shop", "/host/bootstrap.yaml"} {
			if strings.Contains(got, leak) {
				t.Errorf("misleading or sensitive evidence: %s", got)
			}
		}
	}
	data, err := os.ReadFile(log)
	if err != nil || strings.Count(string(data), "goairix-demo-shop\n") != 2 {
		t.Errorf("expected one ownership inspect per status invocation: %q (%v)", data, err)
	}
}

func TestGatewayWithoutSourceModeKeepsMountUnverified(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(`#!/bin/sh
printf '"mount=/host/possibly-bootstrap.yaml"\n"GATEWAY_DISCOVERY_TYPE=etcd"\n'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	got := formatContainerSources(containerSources(t.Context(), "owned-id", true), true, locale.English)
	if !strings.Contains(got, "configuration source: unavailable") || !strings.Contains(got, "upstream discovery: registry (etcd)") {
		t.Fatal(got)
	}
}

func TestPlanDescribesGatewayAndServiceConfigSources(t *testing.T) {
	g := &Gateway{Mode: "managed", Discovery: "registry", ConfigFrom: ConfigFrom{Type: "file"}}
	p := Plan{Manifest: Manifest{Gateway: g}, Services: []ServicePlan{
		{Alias: "shop", PendingClone: true, Binding: Service{ConfigFile: "configs/prod.yaml", SeedFile: "local/seed.yaml", ConfigKey: "/config/shop"}},
		{Alias: "local"},
	}}
	check := func(wants ...string) {
		t.Helper()
		got := p.String()
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %s", want, got)
			}
		}
	}
	check("upstream discovery: registry", "assembled file /etc/gateway/gateway.yaml", "configs/prod.yaml", "local/seed.yaml", "etcd key /config/shop", "assembled file /run/goairix/config.yaml")
	g.ConfigFrom = ConfigFrom{Type: "etcd", Key: "/config/edge", Backend: "config"}
	check("full configuration: etcd key /config/edge on config")
	g.Mode = "external"
	check("operator-managed", "etcd key /config/edge on config", "upstream discovery: registry")
	g.ConfigFrom = ConfigFrom{Type: "file", File: "edge/full.yaml"}
	check("operator-managed", "edge/full.yaml")
	g.ConfigFrom.File = ""
	check("operator-managed", "file not supplied")
}
