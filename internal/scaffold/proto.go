package scaffold

import (
	"bytes"
	"context"
	"fmt"
	"go/token"
	"path"
	"strings"

	"golang.org/x/mod/module"

	"github.com/goairix/cli/internal/locale"
)

// ProtoPlan describes a newly scaffolded gRPC protobuf contract in api/proto/<name>/v1/.
type ProtoPlan struct {
	Changes      ChangeSet
	Path         string
	ServiceName  string
	ProtoPackage string
	ProtoService string
	GoPackage    string
}

// PlanProto previews a goairix/buf-compliant .proto contract inside a service with grpc-server enabled.
func PlanProto(ctx context.Context, root, name string) (ProtoPlan, error) {
	if len(name) > 100 || !businessName.MatchString(name) || token.Lookup(name).IsKeyword() || module.CheckFilePath(name) != nil {
		return ProtoPlan{}, locale.Errorf("invalid proto name %q: use a lowercase Go package name", "契约名称 %q 无效，请使用小写标识符", name)
	}
	switch name {
	case "common", "shared", "internal", "main", "init", "vendor", "testdata":
		return ProtoPlan{}, locale.Errorf("reserved proto name %q", "%q 是保留的契约名称", name)
	}
	c, dir, err := openPlan(root)
	if err != nil {
		return ProtoPlan{}, err
	}
	defer func() { _ = dir.Close() }()
	c.inputs, err = snapshot(ctx, dir, nil, c.files)
	if err != nil {
		return ProtoPlan{}, err
	}
	p, err := ReadProject(dir)
	if err != nil {
		return ProtoPlan{}, err
	}
	if !p.Has("grpc-server") {
		return ProtoPlan{}, locale.Errorf(
			"service %s does not have grpc-server enabled (run `goairix add grpc-server` first)",
			"服务 %s 尚未启用 grpc-server 组件（请先运行 `goairix add grpc-server`）",
			p.Name,
		)
	}

	title := strings.ToUpper(name[:1]) + name[1:]
	relPath := path.Join("api", "proto", name, "v1", p.ProtoFilePrefix()+"_"+name+".proto")
	before, err := readState(dir, relPath)
	if err != nil {
		return ProtoPlan{}, err
	}
	if before.Present {
		return ProtoPlan{}, locale.Errorf("%s already exists", "%s 已存在", relPath)
	}

	protoPkg := p.ProtoNamespace() + "." + name + ".v1"
	goPkg := p.APIModule() + "/generated/go/proto/" + name + "/v1;" + name + "v1"
	protoSvc := title + "Service"

	var buf bytes.Buffer
	_, _ = fmt.Fprintf(&buf, `syntax = "proto3";

package %s;

option go_package = "%s";

service %s {
  rpc Get%s(Get%sRequest) returns (Get%sResponse);
}

message Get%sRequest {
  string id = 1;
}

message Get%sResponse {
  string id = 1;
}
`, protoPkg, goPkg, protoSvc, title, title, title, title, title)

	c.modulePaths = []string{relPath}
	c.files[relPath] = replacement{
		Path:  relPath,
		After: fileState{Present: true, Mode: 0644, Data: buf.Bytes()},
	}
	return ProtoPlan{
		Changes:      c,
		Path:         relPath,
		ServiceName:  p.Name,
		ProtoPackage: protoPkg,
		ProtoService: protoSvc,
		GoPackage:    goPkg,
	}, nil
}

// ApplyProto atomically writes a planned .proto contract into root with directory locking and crash recovery.
func ApplyProto(ctx context.Context, root string, plan ProtoPlan) error {
	return applyChanges(ctx, root, plan.Changes, func(context.Context, string) error { return nil })
}
