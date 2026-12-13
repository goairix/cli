package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestNewDryRun(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	err := Run(context.Background(), root, []string{"new", "greeter-api", "--go-module", "corp.example/platform/greeter/v2", "--components", "gateway", "--dry-run"}, strings.NewReader(""), &out, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"http", "gateway", "go.mod", ".agents/skills/goairix-cli/SKILL.md", "greeter-api", "corp.example/platform/greeter/v2"} {
		if !strings.Contains(out.String(), s) {
			t.Error(s)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "greeter-api")); !os.IsNotExist(err) {
		t.Fatal("preview wrote a directory")
	}
}

func TestGRPCPreviewListsGeneratedProtocol(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), t.TempDir(), []string{"new", "user-api", "--go-module", "example.org/proto/v2", "--components", "grpc-server", "--dry-run"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatal(err)
	}
	hello := "api/generated/go/proto/hello/v1/" + (scaffold.Project{Name: "user-api", Module: "example.org/proto/v2"}).ProtoFilePrefix() + "_hello"
	for _, name := range []string{hello + ".pb.go", hello + "_grpc.pb.go", "internal/di/wire_gen.go", "go.sum"} {
		if !strings.Contains(out.String(), name+"\n") {
			t.Error("missing", name)
		}
	}
}

func TestNewDatabaseFlagValidation(t *testing.T) {
	var out bytes.Buffer
	// Valid --database with database component passes dry-run.
	if err := Run(t.Context(), t.TempDir(), []string{"new", "bookmark-api", "--go-module", "example.com/bookmark-api", "--components", "http,database", "--database", "shared_db", "--dry-run"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatalf("expected valid --database dry-run, got: %v", err)
	}
	// Missing database component fails loudly.
	if err := Run(t.Context(), t.TempDir(), []string{"new", "bookmark-api", "--go-module", "example.com/bookmark-api", "--components", "http", "--database", "shared_db", "--dry-run"}, strings.NewReader(""), &out, false); err == nil {
		t.Fatal("expected --database without database component to fail")
	}
	// Invalid database name fails loudly.
	if err := Run(t.Context(), t.TempDir(), []string{"new", "bookmark-api", "--go-module", "example.com/bookmark-api", "--components", "http,database", "--database", "bad db;drop", "--dry-run"}, strings.NewReader(""), &out, false); err == nil {
		t.Fatal("expected invalid --database name to fail")
	}
}
