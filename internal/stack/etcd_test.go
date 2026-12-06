package stack

import (
	"context"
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
