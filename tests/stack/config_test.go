package stack_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestExternalGatewayEtcdDiscovery(t *testing.T) {
	requireEtcdE2E(t)
	f := startEtcdFixture(t)
	ctx := t.Context()
	req := wire.Request{Operation: "routes", Key: "/gateway", Endpoints: []string{f.URL}, ClusterID: f.ClusterID}
	const doc = "discovery: {type: etcd, etcd: {endpoints: [http://registry:2379], prefix: /http}}\nroutes: [{prefix: /orders, service: orders}]"
	for _, tc := range []struct{ mode, config, field string }{
		{"etcd", doc, ""},
		{"static", "server: {}\n" + doc, "discovery.type"},
		{"etcd", "routes: [{prefix: /orders, service: orders}]", "discovery"},
	} {
		if _, err := f.Client.Put(ctx, req.Key, tc.config); err != nil {
			t.Fatal(err)
		}
		req.Discovery = tc.mode
		res, err := wire.Execute(ctx, req)
		if tc.field == "" {
			if err != nil || res.Routes["/orders"].Service != "orders" {
				t.Errorf("expected external route, got %v (%v)", res.Routes, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("expected error for %s, got %v", tc.field, err)
		}
	}
}

func TestStackConfigTransactions(t *testing.T) {
	requireEtcdE2E(t)
	t.Run("ContainerNetwork", configFromContainerNetwork)
	f := startEtcdFixture(t)
	ctx := t.Context()
	req := wire.Request{Operation: "seed", Endpoints: []string{f.URL}, ClusterID: f.ClusterID, Owner: "dev/shared", Document: []byte("secret: unpublished-in-logs")}
	run := func() (wire.Result, error) { return wire.Execute(ctx, req) }
	value := func(key string) (string, int64) {
		t.Helper()
		r, err := f.Client.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Kvs) == 0 {
			return "", 0
		}
		return string(r.Kvs[0].Value), r.Kvs[0].ModRevision
	}
	for _, key := range []string{"/config/order", "/routes/demo"} {
		req.Key = key
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		v, rev := value(key)
		if v != string(req.Document) || rev == 0 {
			t.Fatal("seed missing")
		}
		_, mr := value(wire.Marker(req.Owner, key))
		if rev != mr {
			t.Fatal("seed was not atomic")
		}
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		if _, r := value(key); r != rev {
			t.Fatal("rewrote existing document")
		}
		if _, err := f.Client.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		if _, r := value(key); r != 0 {
			t.Fatal("restored deleted document")
		}
	}
	req.Key = "/config/user"
	existing, err := f.Client.Put(ctx, req.Key, "manual: content")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	if _, r := value(req.Key); r != existing.Header.Revision {
		t.Fatal("rewrote manual document")
	}
	req.Operation = "preview"
	view, err := run()
	if err != nil || strings.Contains(view.Diff, "manual") || strings.Contains(view.Diff, "secret") {
		t.Fatalf("redaction: %v", err)
	}
	req.Operation = "publish"
	req.Revision = view.Revision
	advanced, err := f.Client.Put(ctx, req.Key, "another: writer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil {
		t.Fatal("accepted stale revision")
	}
	if v, r := value(req.Key); r != advanced.Header.Revision || v != "another: writer" {
		t.Fatal("changed new revision")
	}
	req.Revision = advanced.Header.Revision
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	if v, _ := value(req.Key); v != string(req.Document) {
		t.Fatal("publish missing")
	}
	req.Key = "/config/new"
	req.Revision = 0
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil {
		t.Fatal("accepted stale create")
	}
	marks, err := f.Client.Get(ctx, wire.MarkerPrefix, clientv3.WithPrefix())
	if err != nil {
		t.Fatal(err)
	}
	if len(marks.Kvs) != 3 {
		t.Fatalf("markers: %d", len(marks.Kvs))
	}
	req.Operation = "seed"
	req.Key = "/config/interrupted"
	aborted, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := wire.Execute(aborted, req); err == nil {
		t.Fatal("canceled seed unexpectedly committed")
	}
	if _, rev := value(wire.Marker(req.Owner, req.Key)); rev != 0 {
		t.Fatal("marker after pre-commit interruption")
	}
	type outcome struct{ err error }
	results := make(chan outcome, 2)
	for _, doc := range []string{"one", "two"} {
		next := req
		next.Document = []byte(doc)
		go func() { _, e := wire.Execute(ctx, next); results <- outcome{e} }()
	}
	for range 2 {
		if e := (<-results).err; e != nil {
			t.Fatal(e)
		}
	}
	first, revision := value(req.Key)
	_, marked := value(wire.Marker(req.Owner, req.Key))
	if (first != "one" && first != "two") || revision == 0 || revision != marked {
		t.Fatal("competing seed operations did not commit atomically")
	}

	// Neither of two publishers that observed an absent external key may replace the winner.
	req.Operation, req.Key, req.Revision = "create", "/external/race", 0
	for _, doc := range []string{"first", "second"} {
		next := req
		next.Document = []byte(doc)
		go func() { _, e := wire.Execute(ctx, next); results <- outcome{e} }()
	}
	for range 2 {
		if e := (<-results).err; e != nil {
			t.Fatal(e)
		}
	}
	winner, rev := value(req.Key)
	req.Document = []byte("late")
	if _, err := run(); err != nil {
		t.Fatal(err)
	}
	if doc, next := value(req.Key); (winner != "first" && winner != "second") || doc != winner || next != rev {
		t.Fatal("external create replaced an existing value")
	}
	req.Operation = "seed"

	for _, tc := range []struct{ kind, old, full string }{
		{"service", "{}", "app: {name: order}\nhello: {max_name_runes: 64}"},
		{"gateway", "routes: []", "server: {route_prefix: /v1}\ndiscovery: {type: static, static: {services: []}}\nroutes: []"},
	} {
		req.Key, req.ConfigKind, req.Document = "/legacy/"+tc.kind, tc.kind, []byte(tc.full)
		mark := wire.Marker(req.Owner, req.Key)
		_, err := f.Client.Txn(ctx).Then(clientv3.OpPut(req.Key, tc.old), clientv3.OpPut(mark, "1")).Commit()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		doc, upgraded := value(req.Key)
		if doc != tc.full {
			t.Fatal("unmodified legacy document was not upgraded")
		}
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
		if _, rev := value(req.Key); rev != upgraded {
			t.Fatal("upgraded a document twice")
		}
		_, err = f.Client.Txn(ctx).Then(clientv3.OpPut(req.Key, tc.old), clientv3.OpPut(mark, "1")).Commit()
		if err != nil {
			t.Fatal(err)
		}
		manual := tc.old
		if tc.kind == "service" {
			manual = "app: {name: order}"
		}
		edited, err := f.Client.Put(ctx, req.Key, manual)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run(); err == nil {
			t.Fatal("accepted incomplete operator configuration")
		}
		if doc, rev := value(req.Key); doc != manual || rev != edited.Header.Revision {
			t.Fatal("overwrote operator edit")
		}
	}

}

func configFromContainerNetwork(t *testing.T) {
	netID := privateStackNetwork(t)
	f := startEtcdFixture(t, "--network", netID, "--network-alias", "owned-etcd")
	ctx := t.Context()
	root := t.TempDir()
	rt := stack.EtcdRuntime{Network: netID, HelperImage: fixtureHelperImage(t)}
	b := stack.Backend{Driver: "etcd", Mode: "external", Endpoints: []string{"http://owned-etcd:2379"}, ClusterID: f.ClusterID}
	m := stack.Manifest{SchemaVersion: 1, Name: "fixture", Backends: map[string]stack.Backend{"primary": b, "alias": b}, ConfigCenter: &stack.ConfigCenter{Backend: "primary", KeyPrefix: "/config"}, Services: map[string]stack.Service{"order": {Path: "../order", ConfigKey: "/config/order"}}, Gateway: &stack.Gateway{Mode: "managed", Discovery: "static", Listen: "127.0.0.1:8080", ConfigFrom: stack.ConfigFrom{Type: "etcd", Backend: "alias", Key: "/config/routes"}}}
	save := func() {
		t.Helper()
		doc, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), doc, 0600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() (string, int64) {
		t.Helper()
		resp, err := f.Client.Get(ctx, "/config/order")
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.Kvs) == 0 {
			return "", 0
		}
		return string(resp.Kvs[0].Value), resp.Kvs[0].ModRevision
	}
	plan := func() stack.Plan {
		p := stack.Plan{Manifest: m}
		for alias, binding := range m.Services {
			p.Services = append(p.Services, stack.ServicePlan{Alias: alias, Name: alias, Binding: binding,
				Config: []byte("app: {name: " + alias + "}\nhello: {max_name_runes: 32}\n")})
		}
		return p
	}
	save()
	cfg := fixturePrivateFile(t, "doc.yaml", []byte("app: {name: order}\nhello: {max_name_runes: 64}\nsensitive: foo"))
	if err := stack.VerifyStackEtcd(ctx, root, m, rt); err != nil {
		t.Fatal(err)
	}
	routeBinding := stack.EndpointBinding{Root: root, BackendName: "alias", Purpose: "gateway routes", Key: "/config/routes", Backend: b, Runtime: rt}
	if _, found, err := stack.ReadRouteTargets(ctx, routeBinding, "static"); err != nil || found {
		t.Fatalf("missing external route: %v %v", found, err)
	}
	operatorDoc := "server: {route_prefix: /v1}\ndiscovery: {type: static, static: {services: []}}\nroutes: [{prefix: /api, service: order, strip_prefix: true}]"
	installed, err := f.Client.Put(ctx, "/config/routes", operatorDoc)
	if err != nil {
		t.Fatal(err)
	}
	routesFound, found, err := stack.ReadRouteTargets(ctx, routeBinding, "static")
	if err != nil || !found || routesFound["/api"].Service != "order" {
		t.Fatalf("external routes: %v %v", found, err)
	}
	if _, _, err := stack.ReadRouteTargets(ctx, routeBinding, "etcd"); err == nil || !strings.Contains(err.Error(), "discovery.type") {
		t.Fatalf("accepted incompatible discovery: %v", err)
	}
	if err := stack.VerifyStackEtcd(ctx, root, m, rt); err != nil {
		t.Fatal(err)
	}
	if err := stack.SeedStackDocuments(ctx, root, plan(), rt); err != nil {
		t.Fatal(err)
	}
	existing, err := f.Client.Get(ctx, routeBinding.Key)
	if err != nil || len(existing.Kvs) != 1 || existing.Kvs[0].ModRevision != installed.Header.Revision {
		t.Fatal("existing external gateway changed")
	}
	if doc, rev := snapshot(); rev == 0 || !strings.Contains(doc, "max_name_runes") {
		t.Fatal("missing external service configuration")
	}
	if err := stack.SeedStackDocuments(ctx, root, plan(), rt); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Client.Delete(ctx, routeBinding.Key); err != nil {
		t.Fatal(err)
	}
	if err := stack.SeedStackDocuments(ctx, root, plan(), rt); err != nil {
		t.Fatal(err)
	}
	full, err := f.Client.Get(ctx, routeBinding.Key)
	if err != nil || len(full.Kvs) != 1 || !strings.Contains(string(full.Kvs[0].Value), "discovery:") {
		t.Fatal("missing full external gateway configuration")
	}
	marks, err := f.Client.Get(ctx, wire.MarkerPrefix, clientv3.WithPrefix())
	if err != nil || len(marks.Kvs) != 0 {
		t.Fatal("created ownership markers in external etcd")
	}

	partial := fixturePrivateFile(t, "partial.yaml", []byte("app: {name: order}"))
	original, _ := snapshot()
	const incomplete = "app: {name: order}"
	edited, err := f.Client.Put(ctx, "/config/order", incomplete)
	if err != nil {
		t.Fatal(err)
	}
	if err := stack.SeedStackDocuments(ctx, root, plan(), rt); err == nil || !strings.Contains(err.Error(), "hello") {
		t.Fatalf("accepted incomplete external document: %v", err)
	}
	if got, revision := snapshot(); got != incomplete || revision != edited.Header.Revision {
		t.Fatal("initialization overwrote incomplete external document")
	}
	restored, err := f.Client.Put(ctx, "/config/order", original)
	if err != nil {
		t.Fatal(err)
	}
	if err := stack.PublishStackConfig(ctx, root, "order", partial, plan(), rt, locale.English, func(string) error {
		t.Fatal("partial settings reached preview")
		return nil
	}); err == nil || !strings.Contains(err.Error(), "hello") {
		t.Fatalf("partial configuration was not rejected: %v", err)
	}
	if next, rev := snapshot(); next != original || rev != restored.Header.Revision {
		t.Fatal("partial publication changed etcd")
	}

	var rev int64
	err = stack.PublishStackConfig(ctx, root, "order", cfg, plan(), rt, locale.Chinese, func(view string) error {
		if !strings.Contains(view, "预览修订号") || strings.Contains(view, "sensitive") || strings.Contains(view, "foo") || !strings.Contains(view, f.ClusterID) || !strings.Contains(view, "/config/order") {
			t.Errorf("unexpected preview: %s", view)
		}
		put, e := f.Client.Put(ctx, "/config/order", "human: latest")
		if e == nil {
			rev = put.Header.Revision
		}
		return e
	})
	if err == nil || !strings.Contains(err.Error(), "preview again") {
		t.Fatal(err)
	}
	if v, r := snapshot(); v != "human: latest" || rev != r {
		t.Fatal("stale update replaced manual value")
	}
	m.Gateway.ConfigFrom.Key = "/config/order"
	save()
	err = stack.PublishStackConfig(ctx, root, "order", cfg, plan(), rt, locale.English, func(string) error { t.Fatal("allowed reserved route preview"); return nil })
	if err == nil || !strings.Contains(err.Error(), "gateway config") || !strings.Contains(err.Error(), "conflicts") {
		t.Fatal(err)
	}
	if _, r := snapshot(); r != rev {
		t.Fatal("overwrote reserved route")
	}
	m.Gateway.ConfigFrom.Key = "/config/routes"
	save()
	if err := stack.PublishStackConfig(ctx, root, "order", cfg, plan(), rt, locale.English, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if v, _ := snapshot(); v != "app: {name: order}\nhello: {max_name_runes: 64}\nsensitive: foo" {
		t.Fatal("publish wrote wrong bytes")
	}

	// A fresh runtime can recover exclusively from the owned cluster's durable markers.
	m.Backends = map[string]stack.Backend{"primary": {Driver: "etcd", Mode: "managed", Members: 1}}
	rt.Backends = map[string]stack.Backend{"primary": b}
	m.Gateway.ConfigFrom.Backend = "primary"
	if _, err := f.Client.Delete(ctx, "/config/routes"); err != nil {
		t.Fatal(err)
	}
	if err := stack.SeedStackDocuments(ctx, root, plan(), rt); err != nil {
		t.Fatal(err)
	}
	routes, err := f.Client.Get(ctx, "/config/routes")
	if err != nil {
		t.Fatal(err)
	}
	if len(routes.Kvs) != 1 || !strings.Contains(string(routes.Kvs[0].Value), "server:") {
		t.Fatal("wrong route seed")
	}
	m.Services["new"] = stack.Service{ConfigKey: "/config/new"}
	if err := stack.SeedStackDocuments(ctx, t.TempDir(), plan(), rt); err != nil {
		t.Fatal(err)
	}
	newKey, err := f.Client.Get(ctx, "/config/new")
	if err != nil || len(newKey.Kvs) != 1 || !strings.Contains(string(newKey.Kvs[0].Value), "max_name_runes") {
		t.Fatal("wrong service seed")
	}
	if _, err := f.Client.Delete(ctx, "/config/order"); err != nil {
		t.Fatal(err)
	}
	if err := stack.SeedStackDocuments(ctx, t.TempDir(), plan(), rt); err == nil || !strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("started without its configuration: %v", err)
	}
	if _, rev := snapshot(); rev != 0 {
		t.Fatal("restored deleted key after local state loss")
	}

}

func TestManagedGatewayPublication(t *testing.T) {
	requireEtcdE2E(t)
	f := securedEtcd(t)
	rt := stack.EtcdRuntime{Network: f.Network, HelperImage: fixtureHelperImage(t)}
	root := t.TempDir()
	const key = "/config/order" // The fixture grants its reader and publisher access to this single key.
	m := stack.Manifest{
		SchemaVersion: 1, Name: "shop",
		Backends: map[string]stack.Backend{"routes": {Mode: "external", Driver: "etcd", ClusterID: f.ClusterID, Endpoints: []string{"https://" + f.Name + ":2379"}, TLS: stack.TLS{CAFile: f.CAPath}}},
		Gateway:  &stack.Gateway{Mode: "managed", Listen: "127.0.0.1:8080", Discovery: "static", ConfigFrom: stack.ConfigFrom{Type: "etcd", Backend: "routes", Key: key, Auth: f.Roles["config"], PublishAuth: f.Roles["publisher"]}},
		Services: map[string]stack.Service{"order": {Path: "order", HTTP: &stack.HTTPBinding{Route: &stack.Route{Prefix: "/orders"}}}},
	}
	save := func() {
		t.Helper()
		body, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	plan := stack.Plan{Manifest: m, Services: []stack.ServicePlan{{Alias: "order", Name: "orders", HTTPPort: 8000, Binding: m.Services["order"]}}}
	const complete = "server: {route_prefix: /private-policy}\ndiscovery: {type: static, static: {services: {orders: [{host: order, port: 8000}]}}}\nroutes: [{prefix: /orders, service: orders}]"
	file := fixturePrivateFile(t, "gateway.yaml", []byte(complete))
	publish := func(file string, preview func(string) error) error {
		return stack.PublishStackConfig(t.Context(), root, "gateway", file, plan, rt, locale.English, preview)
	}
	plan.Services[0].PendingClone = true
	if err := publish(file, func(string) error { t.Fatal("previewed incomplete route bindings"); return nil }); err == nil || !strings.Contains(err.Error(), "order") {
		t.Fatalf("accepted pending routed checkout: %v", err)
	}
	plan.Services[0].PendingClone = false
	invalid := fixturePrivateFile(t, "bad.yaml", []byte(strings.Replace(complete, "port: 8000", "port: 9999", 1)))
	if err := publish(invalid, func(string) error { t.Fatal("previewed invalid bindings"); return nil }); err == nil || !strings.Contains(err.Error(), "discovery.static.services.orders") {
		t.Fatalf("invalid gateway: %v", err)
	}
	if err := publish(file, func(view string) error {
		if !strings.Contains(view, key) || !strings.Contains(view, f.ClusterID) || strings.Contains(view, "private-policy") {
			t.Errorf("gateway preview: %s", view)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := f.Admin.Get(t.Context(), key)
	if err != nil || len(resp.Kvs) != 1 || string(resp.Kvs[0].Value) != complete {
		t.Fatalf("wrong publication: %v", err)
	}
	err = publish(file, func(string) error { _, e := f.Admin.Put(t.Context(), key, "operator update"); return e })
	if err == nil || !strings.Contains(err.Error(), "preview again") {
		t.Fatalf("concurrent publication: %v", err)
	}
	resp, err = f.Admin.Get(t.Context(), key)
	if err != nil || len(resp.Kvs) != 1 || string(resp.Kvs[0].Value) != "operator update" {
		t.Fatalf("overwrote operator update: %v", err)
	}
	m.ConfigCenter = &stack.ConfigCenter{Backend: "routes", KeyPrefix: "/config", Auth: f.Roles["config"], PublishAuth: f.Roles["publisher"]}
	binding := m.Services["order"]
	binding.ConfigKey = key
	m.Services["order"] = binding
	plan.Manifest = m
	save()
	if err := publish(file, func(string) error { t.Fatal("previewed reserved key"); return nil }); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("gateway key shared with service: %v", err)
	}

	const serviceDoc = "app: {name: gateway-business}\n"
	m.Gateway = nil
	m.Services = map[string]stack.Service{"gateway": {Path: "gateway-business", ConfigKey: key}}
	plan = stack.Plan{Manifest: m, Services: []stack.ServicePlan{{Alias: "gateway", Binding: m.Services["gateway"], Config: []byte(serviceDoc)}}}
	save()
	if err := publish(fixturePrivateFile(t, "service.yaml", []byte(serviceDoc)), func(string) error { return nil }); err != nil {
		t.Fatalf("business service named gateway: %v", err)
	}
	resp, err = f.Admin.Get(t.Context(), key)
	if err != nil || len(resp.Kvs) != 1 || string(resp.Kvs[0].Value) != serviceDoc {
		t.Fatalf("wrong service publication: %v", err)
	}
}

func TestExternalNetworkConfigRecovery(t *testing.T) {
	requireEtcdE2E(t)
	network := privateStackNetwork(t)
	backend := startEtcdFixture(t, "--network", network, "--network-alias", "config-store")
	f := newRuntimeFixture(t)
	cloneFixture(t, f.root, "gateway", "ef15d3bd4c6fa23b1ee951ee1c84e77fd680026d")
	const key = "/config/gateway"
	f.edit(func(m *stack.Manifest) {
		m.Network = &stack.Network{External: f.run("docker", "network", "inspect", "--format", "{{.Name}}", network)}
		m.Backends = map[string]stack.Backend{"team": {
			Driver: "etcd", Mode: "external", ClusterID: backend.ClusterID, Endpoints: []string{"http://config-store:2379"},
		}}
		m.Gateway = &stack.Gateway{Mode: "managed", Listen: freeAddr(t), Discovery: "static",
			ConfigFrom: stack.ConfigFrom{Type: "etcd", Backend: "team", Key: key}}
	})
	if _, err := backend.Client.Put(t.Context(), key, "operator_note: keep"); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "config publish gateway") {
		t.Fatalf("expected configuration recovery instructions: %v %s", err, out)
	}
	file := filepath.Join(f.base, "repair.yaml")
	f.run(f.cli, "stack", "config", "render", "gateway", "--out", file)
	doc, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(doc, []byte("\noperator_note: keep\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	f.run(f.cli, "stack", "config", "publish", "gateway", "--file", file)
	f.run(f.cli, "stack", "up")
	if got := f.run("docker", "inspect", "--format", "{{.State.Running}}", f.project+"-gateway"); got != "true" {
		t.Fatalf("gateway did not resume: %s", got)
	}
	// A failed candidate build leaves the deployed gateway serving, but cannot authorize a targeted reload.
	gatewayID := f.run("docker", "inspect", "--format", "{{.Id}}", f.project+"-gateway")
	broken := filepath.Join(f.root, "gateway", "cmd", "gateway", "fixture_build.go")
	if err := os.WriteFile(broken, []byte("package main\nvar _ = missingBuildFixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "docker compose") {
		t.Fatalf("expected the candidate gateway build to fail: %v %s", err, out)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "dev", "gateway"); err == nil || !strings.Contains(out, "apply the stack manifest") {
		t.Fatalf("dev used an unconfirmed Compose file after build failure: %v %s", err, out)
	}
	if got := f.run("docker", "inspect", "--format", "{{.Id}} {{.State.Running}}", f.project+"-gateway"); got != gatewayID+" true" {
		t.Fatalf("failed build disturbed the running gateway: %s", got)
	}
	f.run(f.cli, "stack", "up")
	// A subsequent failed admission must not leave dev using candidate deployment state.
	if _, err := backend.Client.Put(t.Context(), key, "incomplete: true"); err != nil {
		t.Fatal(err)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "up"); err == nil || !strings.Contains(out, "config publish gateway") {
		t.Fatalf("expected admission failure: %v %s", err, out)
	}
	if out, err := localRun(f.root, nil, f.cli, "stack", "dev", "gateway"); err == nil || !strings.Contains(out, "apply the stack manifest") {
		t.Fatalf("dev attempted reload on an unconfirmed deployment: %v %s", err, out)
	}
}
