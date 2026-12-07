package stack_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestGatewayPrefixEtcdProjection(t *testing.T) {
	requireEtcdE2E(t)
	f := startEtcdFixture(t)
	req := wire.Request{Operation: "route-prefix", Key: "/gateway", Endpoints: []string{f.URL}, ClusterID: f.ClusterID}
	ctx := t.Context()
	for _, tc := range []struct{ doc, want string }{
		{"server: {}\nprivate: private-fixture", ""},
		{"server: {route_prefix: /v1/}\nprivate: private-fixture", "/v1"},
	} {
		put, err := f.Client.Put(ctx, req.Key, tc.doc)
		if err != nil {
			t.Fatal(err)
		}
		result, err := wire.Execute(ctx, req)
		if err != nil || result.RoutePrefix == nil || *result.RoutePrefix != tc.want || result.Revision != put.Header.Revision {
			t.Fatalf("expected prefix %q at revision %d (%v)", tc.want, put.Header.Revision, err)
		}
		b, err := json.Marshal(result)
		if err != nil || strings.Contains(string(b), "private-fixture") {
			t.Fatal("unexpected projection of configuration data")
		}
	}
}
