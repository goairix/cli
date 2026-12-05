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
