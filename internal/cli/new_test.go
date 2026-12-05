package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewDryRun(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	err := Run(context.Background(), root, []string{"new", "greeter-api", "--module", "corp.example/platform/greeter/v2", "--components", "gateway", "--dry-run"}, strings.NewReader(""), &out, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"http", "gateway", "go.mod", "greeter-api", "corp.example/platform/greeter/v2"} {
		if !strings.Contains(out.String(), s) {
			t.Error(s)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "greeter-api")); !os.IsNotExist(err) {
		t.Fatal("preview wrote a directory")
	}
}
