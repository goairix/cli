package scaffold

import (
	"slices"
	"testing"
)

func TestResolveComponents(t *testing.T) {
	c := Catalog{Components: map[string]Component{"http": {}, "gateway": {Requires: []string{"http"}}, "registry": {RequiresAny: []string{"grpc-server", "grpc-client"}}, "grpc-server": {}, "grpc-client": {}}, Aliases: map[string][]string{"grpc": {"grpc-server", "grpc-client"}}, Entries: []string{"http", "grpc-server"}}
	got, err := c.Resolve([]string{"gateway"}, []string{"grpc", "gateway", "registry"})
	if err != nil || !slices.Equal(got, []string{"gateway", "grpc-client", "grpc-server", "http", "registry"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, choice := range []string{"registry", "grpc-client", "other", ""} {
		if _, err := c.Resolve(nil, []string{choice}); err == nil {
			t.Errorf("accepted %q", choice)
		}
	}
}
func TestProjectIdentity(t *testing.T) {
	for _, n := range []string{"..", "x/y", "-flags", "one.two", " x", "one--two", "NUL"} {
		p := Project{Name: n, Module: "example.org/a"}
		if p.Validate() == nil {
			t.Errorf("accepted %q", n)
		}
	}
	if err := (Project{Name: "greeter-api", Module: "corp.example/platform/greeter/v2"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAPIModule(t *testing.T) {
	for root, want := range map[string]string{
		"corp.example/team/app":    "corp.example/team/app/api",
		"corp.example/team/app/v2": "corp.example/team/app/api",
		"gopkg.in/team/app.v2":     "github.com/team/app/api",
		"gopkg.in/app.v2":          "github.com/go-app/app/api",
	} {
		if got := (Project{Module: root}).APIModule(); got != want {
			t.Errorf("%s contract = %q, want %q", root, got, want)
		}
	}
}

func TestProtoIdentitiesUseOnlyThePublishedModule(t *testing.T) {
	service := Project{Name: "greeter", Module: "corp.example/team/my-app/v2"}
	if got := service.ProtoNamespace(); got != "corp_example.team.my_app" {
		t.Fatalf("unexpected public package %q", got)
	}
	renamed := Project{Name: "billing", Module: "corp.example/team/my-app"}
	if service.ProtoNamespace() != renamed.ProtoNamespace() || service.ProtoFilePrefix() != renamed.ProtoFilePrefix() {
		t.Fatal("service name or root major changed the contract's identity")
	}
	packages, files := map[string]bool{}, map[string]bool{}
	for _, mod := range []string{"corp.example/team/my-app", "corp.example/team/my_app", "corp.example/team/MyApp", "corp.example/team/my.app", "team.corp.example/my-app", "corp.example/1/my-app", "corp.example/x-1/my-app"} {
		p := Project{Name: "greeter", Module: mod}
		namespace, prefix := p.ProtoNamespace(), p.ProtoFilePrefix()
		if packages[namespace] || files[prefix] {
			t.Fatalf("%s collides at %q or %q", mod, namespace, prefix)
		}
		packages[namespace], files[prefix] = true, true
	}
}
