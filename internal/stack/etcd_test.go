package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/stack/helper/wire"
)

func TestStackExternalEtcd(t *testing.T) {
	for _, url := range []string{"", "http://user:secret@host:2379", "http://host:2379/?token=secret", "ftp://host:2379", "https://host:2379/path"} {
		_, err := wire.Execute(context.Background(), wire.Request{Operation: "verify", ClusterID: "123", Endpoints: []string{url}, Key: "/key"})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe error: %v", err)
		}
	}
}

func TestLegacyGatewayConfigReaderNetwork(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nfor arg do [ \"$arg\" = edge-network ] && { echo '{}'; exit 0; }; done\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	binding := EndpointBinding{
		Purpose: gatewayConfigRead, Backend: Backend{Endpoints: []string{"http://etcd:2379"}},
		Runtime: EtcdRuntime{Network: "default", HelperImage: "helper", Networks: map[string]string{"gateway route read": "edge-network"}},
	}
	if _, err := VerifyEndpoints(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
}
