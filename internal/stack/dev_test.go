package stack

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestDevComposePreservesOtherServices(t *testing.T) {
	r := runtimeState{dir: t.TempDir()}
	path := filepath.Join(r.dir, "compose.yaml")
	const original = "name: dev\nservices:\n  web: {image: old}\n  other: {environment: {LITERAL: '$${HOME}', SECRET: '${PASS:?}'}}\nnetworks: {default: {external: true}}\n"
	writeTestFile(t, path, original)
	doc, err := r.devCompose("web")
	if err != nil {
		t.Fatal(err)
	}
	doc.Services["web"] = map[string]any{"image": "new", "command": []string{"$HOME"}}
	if err := r.writeCompose(doc); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image: new", "$$HOME", "$${HOME}", "${PASS:?}", "external: true"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("lost %q: %s", want, got)
		}
	}
}

func TestDevRejectsReplacedNetwork(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nprintf '%s' '\"actual\" {}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	r := runtimeState{Networks: map[string]string{"default": "actual", "edge": "old"}}
	doc := composeFile{Networks: map[string]any{"default": map[string]any{"name": "private"}, "edge": map[string]any{"name": "public"}}}
	if err := r.checkDevNetworks(t.Context(), &doc); err == nil {
		t.Fatal("accepted replacement network")
	}
	r.Networks["edge"] = "actual"
	if err := r.checkDevNetworks(t.Context(), &doc); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyFailedDevMigratesWithoutBlockingStack(t *testing.T) {
	history := t.TempDir()
	writeTestFile(t, filepath.Join(history, "runtime.json"), `{"Stage":"dev gateway","Owner":"owner","Daemon":"daemon","Project":"shop"}`)
	r := runtimeState{history: history, Owner: "owner", Daemon: "daemon", Project: "shop"}
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	if r.Stage != "applied" {
		t.Fatalf("legacy stage still blocks other services: %s", r.Stage)
	}
	// Recording an intermediate Docker mutation must survive an interrupted CLI.
	r.composeOverride = "compose-dev-temporary.yaml"
	if err := r.save("creating passport"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(history, "runtime.json"))
	var persisted struct {
		Stage      string
		PendingDev map[string]bool
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Stage != "applied" || !persisted.PendingDev["gateway"] {
		t.Fatalf("lost pending gateway reload: %+v", persisted)
	}
}

func TestRemoteDevRequiresCompletedStackUpgrade(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 1\nname: demo\nbackends: {shared: {driver: etcd, mode: managed, members: 1}}\nconfigCenter: {backend: shared, keyPrefix: /cfg/}\nservices: {orders: {path: orders, configKey: /cfg/orders}}\n")
	m, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	r := runtimeState{root: root, Stage: "applied", AppliedManifest: m, Services: []serviceObservation{{Alias: "orders"}}}
	if err := r.reloadDev(t.Context(), "orders", locale.English, io.Discard); err == nil || !strings.Contains(err.Error(), "stack up to initialize") {
		t.Fatalf("remote reload attempted before configuration migration: %v", err)
	}
}
