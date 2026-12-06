package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackInitPlan(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := Run(t.Context(), root, []string{"stack", "init", "shop-dev"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "shop-dev")
	if err := Run(t.Context(), root, []string{"stack", "init", "shop-dev"}, nil, &out, false); err == nil {
		t.Fatal("existing directory accepted")
	}
	var previous string
	for i := 0; i < 2; i++ {
		out.Reset()
		if err := Run(t.Context(), dir, []string{"stack", "plan"}, nil, &out, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "shop-dev") || i > 0 && previous != out.String() {
			t.Fatalf("unstable plan: %s", out.String())
		}
		previous = out.String()
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("offline plan wrote files: %v %v", entries, err)
	}
}
