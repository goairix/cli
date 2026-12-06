package integration

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddStandaloneGRPCContract(t *testing.T) {
	parent := t.TempDir()
	bin := filepath.Join(parent, "goairix")
	runAt(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	runAt(t, parent, bin, "new", "greeter", "--go-module", "corp.example/team/app/v2", "--components", "http,grpc-client")
	root := filepath.Join(parent, "greeter")
	api := filepath.Join(root, "api")
	if _, err := os.Stat(api); !os.IsNotExist(err) {
		t.Fatalf("client-only project unexpectedly contains an API: %v", err)
	}
	runAt(t, root, "go", "mod", "edit", "-replace=example.org/fork=../fork")
	runAt(t, root, bin, "add", "grpc-server")
	const contract = "corp.example/team/app/api"
	if got := strings.TrimSpace(runAt(t, api, "go", "list", "-m")); got != contract {
		t.Fatalf("contract module = %q", got)
	}
	rootMod := string(fileBytes(t, filepath.Join(root, "go.mod")))
	for _, want := range []string{"example.org/fork => ../fork", contract + " => ./api", contract + " v0.0.0"} {
		if !strings.Contains(rootMod, want) {
			t.Fatalf("missing %q in root go.mod", want)
		}
	}
	// A later add must publish both dependency files regenerated for user-owned API source.
	putBytes(t, filepath.Join(api, "extra.go"), []byte("package api\nimport _ \"golang.org/x/net/ipv4\"\n"))
	if err := os.Remove(filepath.Join(api, "go.sum")); err != nil {
		t.Fatal(err)
	}
	// Buf removes the former generated filenames when the source is renamed.
	bufConfig := filepath.Join(api, "buf.gen.yaml")
	replaceFile(t, bufConfig, "version: v2", "version: v2\nclean: true")
	protoDir := filepath.Join(api, "proto/hello/v1")
	oldStem := readRecord(t, root).ProtoFilePrefix() + "_hello"
	proto := filepath.Join(protoDir, "renamed_hello.proto")
	if err := os.Rename(filepath.Join(protoDir, oldStem+".proto"), proto); err != nil {
		t.Fatal(err)
	}
	runAt(t, root, bin, "add", "health")
	for _, suffix := range []string{".pb.go", "_grpc.pb.go"} {
		name := filepath.Join(api, "generated/go/proto/hello/v1", oldStem+suffix)
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("obsolete generator output %s survived add: %v", name, err)
		}
	}
	runAt(t, api, "go", "test", "-mod=readonly", "./...")
	for _, dir := range []string{root, api} {
		runAt(t, dir, "go", "mod", "tidy", "-diff")
	}
	initDeveloperTools(t, root)
	runAt(t, root, "make", "proto-lint", "test")
	runAt(t, root, "git", "add", "api")
	runAt(t, root, "git", "-c", "core.hooksPath=/dev/null", "commit", "-m", "test: freeze initial contract")
	runAt(t, root, "git", "tag", "api/v0.1.0")
	runAt(t, root, "make", "proto-breaking")
	before := fileBytes(t, proto)
	putBytes(t, proto, bytes.Replace(before, []byte("rpc SayHello("), []byte("rpc Wave("), 1))
	if out := releaseCmd(t, os.Environ(), false, root, "make", "proto-breaking"); !strings.Contains(out, "SayHello") {
		t.Fatalf("missing breaking RPC diagnostic: %s", out)
	}
	putBytes(t, proto, before)

	// The consumer links both independently generated contracts, even with identical project names.
	second := t.TempDir()
	runAt(t, second, bin, "new", "greeter", "--go-module", "corp.example/other/app", "--components", "grpc-server")
	otherAPI := filepath.Join(second, "greeter", "api")
	const other = "corp.example/other/app/api"
	client := t.TempDir()
	runAt(t, client, "go", "mod", "init", "example.org/consumer")
	runAt(t, client, "go", "mod", "edit", "-require="+contract+"@v0.0.0", "-replace="+contract+"="+api,
		"-require="+other+"@v0.0.0", "-replace="+other+"="+otherAPI)
	putBytes(t, filepath.Join(client, "main.go"), []byte(`package main

import (
	"context"
	"fmt"
	"os"
	"time"

	othercommon "corp.example/other/app/api/generated/go/proto/common/v1"
	otherhello "corp.example/other/app/api/generated/go/proto/hello/v1"
	common "corp.example/team/app/api/generated/go/proto/common/v1"
	pb "corp.example/team/app/api/generated/go/proto/hello/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func main() {
	server := grpc.NewServer()
	pb.RegisterHelloServiceServer(server, &pb.UnimplementedHelloServiceServer{})
	otherhello.RegisterHelloServiceServer(server, &otherhello.UnimplementedHelloServiceServer{})
	common.RegisterMetadataServiceServer(server, &common.UnimplementedMetadataServiceServer{})
	othercommon.RegisterMetadataServiceServer(server, &othercommon.UnimplementedMetadataServiceServer{})
	if len(server.GetServiceInfo()) != 4 { panic("contract registration collision") }
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := grpc.NewClient(os.Args[1], grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { panic(err) }
	defer conn.Close()
	out, err := pb.NewHelloServiceClient(conn).SayHello(ctx, &pb.SayHelloRequest{Name: "Ada"}, grpc.WaitForReady(true))
	if err != nil { panic(err) }
	helloMeta, err := pb.NewHelloServiceClient(conn).Metadata(ctx, &common.MetadataRequest{})
	if err != nil { panic(err) }
	commonMeta, err := common.NewMetadataServiceClient(conn).Metadata(ctx, &common.MetadataRequest{})
	if err != nil { panic(err) }
	if helloMeta.GetMetadata().GetServiceName() != "greeter.HelloService" ||
		commonMeta.GetMetadata().GetServiceName() != helloMeta.GetMetadata().GetServiceName() {
		panic(fmt.Sprintf("unexpected metadata: %v, %v", helloMeta, commonMeta))
	}
	fmt.Println(out.GetGreeting(), out.GetServedBy())
}
`))
	runAt(t, client, "go", "mod", "tidy")
	server := filepath.Join(parent, "server")
	runAt(t, root, "go", "build", "-o", server, ".")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, server)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "INSTANCE_ID=greeter-one", "SERVER_HTTP_ENABLED=false", "SERVER_GRPC_ENABLED=true", "SERVER_GRPC_PORT="+port)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		stop()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	if got := strings.TrimSpace(runAt(t, client, "go", "run", ".", addr)); got != "Hello, Ada! greeter-one" {
		t.Fatalf("external caller received %q", got)
	}
}
