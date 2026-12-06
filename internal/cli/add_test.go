package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestAddDryRunListsRegeneratedFiles(t *testing.T) {
	root := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := scaffold.NewProject(pack, "edited", "example.org/edited", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	files["api/proto/local.proto"] = scaffold.File{Data: []byte("syntax = \"proto3\";\n// service None {}\nmessage Local {}\n"), Mode: 0644}
	for p, f := range files {
		dst := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, f.Data, f.Mode); err != nil {
			t.Fatal(err)
		}
	}
	preview := func(name string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), root, []string{"add", name, "--dry-run"}, strings.NewReader(""), &out, false); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	out := preview("grpc-server")
	hello := "api/generated/go/proto/hello/v1/" + project.ProtoFilePrefix() + "_hello"
	for _, p := range []string{"go.sum", "internal/di/wire_gen.go", "api/generated/go/proto/local.pb.go", hello + ".pb.go", hello + "_grpc.pb.go"} {
		if !strings.Contains(out, "regenerated "+p+"\n") {
			t.Errorf("missing generated output %s", p)
		}
	}
	if strings.Contains(out, "local_grpc.pb.go") {
		t.Fatal("message-only proto gained gRPC stub")
	}
	if err := os.Remove(filepath.Join(root, "internal/di/wire.go")); err != nil {
		t.Fatal(err)
	}
	if out := preview("redis"); strings.Contains(out, "wire_gen.go") || strings.Contains(out, "local.pb.go") {
		t.Fatal("advertised generation without injector or Buf configuration")
	}
	if err := os.WriteFile(filepath.Join(root, "api/buf.gen.yaml"), []byte("version: v2\nplugins:\n  - local: protoc-gen-go\n    out: owned\n    opt: [paths=source_relative]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "api/buf.yaml"), []byte("version: v2\nmodules: [{path: proto}]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "api/ignored.proto"), []byte("message Ignore {}"), 0644); err != nil {
		t.Fatal(err)
	}
	if out := preview("redis"); !strings.Contains(out, "regenerated api/owned/local.pb.go\n") || strings.Contains(out, "ignored.pb.go") {
		t.Fatal("incorrect local Buf module and output layout", out)
	}
	if out := preview("http"); strings.Contains(out, "regenerated") || !strings.Contains(out, "already installed") {
		t.Fatal("repeated add previewed generation")
	}
}
