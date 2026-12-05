package scaffold

import (
	"slices"
	"testing"
)

func TestNewPreviewIncludesOnlyGeneratedProtobufOutputs(t *testing.T) {
	files := map[string]File{
		"api/buf.yaml": {Data: []byte("modules: [{path: .}]")},
		"api/buf.gen.yaml": {Data: []byte(`plugins:
  - {local: protoc-gen-go, out: generated/go, opt: paths=source_relative}
  - {local: protoc-gen-go-grpc, out: generated/go, opt: paths=source_relative}`)},
		"api/proto/common/v1/code.proto":     {Data: []byte("enum Code {}")},
		"api/proto/common/v1/metadata.proto": {Data: []byte("service MetadataService {}")},
	}
	paths, err := GeneratedPaths(files)
	if err != nil {
		t.Fatal(err)
	}
	const common = "api/generated/go/proto/common/v1/"
	if !slices.Contains(paths, common+"code.pb.go") || slices.Contains(paths, common+"code_grpc.pb.go") ||
		!slices.Contains(paths, common+"metadata_grpc.pb.go") {
		t.Fatal(paths)
	}
}
