package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestLinkAndUnlinkPeerAPI(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "passport"), "passport", "example.com/agent/passport", []string{"http", "grpc-server"})
	writeMinimalService(t, filepath.Join(root, "chat"), "chat", "example.com/agent/chat", []string{"http", "grpc-client"})
	if err := os.MkdirAll(filepath.Join(root, "passport", "api"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "passport", "api", "go.mod"), []byte("module example.com/agent/passport/api\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Services: map[string]Service{
			"passport": {Path: "passport"},
			"chat":     {Path: "chat"},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := LinkPeerAPI(t.Context(), root, "chat", "passport", LinkOptions{NoTidy: true}, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "%!(EXTRA") || !strings.Contains(buf.String(), "请先在 passport 执行 `goairix proto release`") {
		t.Fatalf("unexpected Chinese link output:\n%s", buf.String())
	}
	chatMod, err := os.ReadFile(filepath.Join(root, "chat", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(chatMod), "replace ") {
		t.Fatalf("chat/go.mod must NOT contain local replace directive:\n%s", string(chatMod))
	}
	if !strings.Contains(string(chatMod), "example.com/agent/passport/api v0.0.0") {
		t.Fatalf("chat/go.mod missing passport/api require:\n%s", string(chatMod))
	}
	goWork, err := os.ReadFile(filepath.Join(root, GoWorkFile))
	if err != nil {
		t.Fatalf("expected workspace go.work to be created: %v", err)
	}
	for _, want := range []string{"./chat", "./passport", "./passport/api"} {
		if !strings.Contains(string(goWork), want) {
			t.Fatalf("go.work missing %q:\n%s", want, string(goWork))
		}
	}
	updatedManifest, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if updatedManifest.Services["chat"].GRPCClients["passport"].Target != "passport" {
		t.Fatalf("expected grpcClients.passport binding in manifest, got %+v", updatedManifest.Services["chat"].GRPCClients)
	}

	links, err := ListLocalLinks(root)
	if err != nil || len(links) != 1 || links[0].Caller != "chat" || !links[0].ViaGoWork || links[0].LegacyReplace {
		t.Fatalf("unexpected local links: %+v err=%v", links, err)
	}

	// Unlink removes the api require cleanly.
	buf.Reset()
	if err := LinkPeerAPI(t.Context(), root, "chat", "passport", LinkOptions{Unlink: true, NoTidy: true}, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	links, err = ListLocalLinks(root)
	if err != nil || len(links) != 0 {
		t.Fatalf("expected 0 links after unlink, got %+v err=%v", links, err)
	}
}

func TestLinkPeerAPIWithEtcdZeroConfigAndStatic(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "passport"), "passport", "example.com/agent/passport", []string{"http", "grpc-server", "registry"})
	writeMinimalService(t, filepath.Join(root, "chat"), "chat", "example.com/agent/chat", []string{"http", "grpc-client"})
	if err := os.MkdirAll(filepath.Join(root, "passport", "api"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "passport", "api", "go.mod"), []byte("module example.com/agent/passport/api\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Services: map[string]Service{
			"passport": {Path: "passport"},
			"chat":     {Path: "chat"},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	// Default with etcd enabled: local replace added, NO grpcClients written to manifest.
	var buf bytes.Buffer
	if err := LinkPeerAPI(t.Context(), root, "chat", "passport", LinkOptions{NoTidy: true}, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "%!(EXTRA") || !strings.Contains(buf.String(), "请先在 passport 执行 `goairix proto release`") {
		t.Fatalf("unexpected Chinese link output:\n%s", buf.String())
	}
	updatedManifest, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(updatedManifest.Services["chat"].GRPCClients) != 0 {
		t.Fatalf("expected zero-config discovery without grpcClients in manifest, got %+v", updatedManifest.Services["chat"].GRPCClients)
	}
	if !strings.Contains(buf.String(), `clients.Dial("passport.<Service>")`) {
		t.Fatalf("expected clients.Dial guidance in output:\n%s", buf.String())
	}

	// Explicit --static writes grpcClients even when etcd is enabled.
	buf.Reset()
	if err := LinkPeerAPI(t.Context(), root, "chat", "passport", LinkOptions{Static: true, NoTidy: true}, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	updatedManifest, err = Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if updatedManifest.Services["chat"].GRPCClients["passport"].Target != "passport" {
		t.Fatalf("expected static grpcClients.passport binding, got %+v", updatedManifest.Services["chat"].GRPCClients)
	}
}
