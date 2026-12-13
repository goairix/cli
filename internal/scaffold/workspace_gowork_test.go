package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageWorkspaceGoWorkReplaces(t *testing.T) {
	ws := t.TempDir()
	if eval, err := filepath.EvalSymlinks(ws); err == nil {
		ws = eval
	}
	userAPI := filepath.Join(ws, "user", "api")
	orderDir := filepath.Join(ws, "order")
	candDir := filepath.Join(ws, ".goairix-add-test")
	for _, d := range []string{userAPI, orderDir, candDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "go.work"), []byte("go 1.26.11\n\nuse (\n\t./order\n\t./user/api\n)\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userAPI, "go.mod"), []byte("module example.com/shop/user/api\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	orderMod := "module example.com/shop/order\n\ngo 1.26.11\n\nrequire example.com/shop/user/api v0.0.0\n"
	candModPath := filepath.Join(candDir, "go.mod")
	if err := os.WriteFile(candModPath, []byte(orderMod), 0644); err != nil {
		t.Fatal(err)
	}

	cleanup, err := stageWorkspaceGoWorkReplaces(orderDir, candDir)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := os.ReadFile(candModPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(staged), "replace example.com/shop/user/api => ") {
		t.Fatalf("expected temporary replace in candidate go.mod, got:\n%s", string(staged))
	}

	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(candModPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(restored), "replace ") {
		t.Fatalf("expected temporary replace stripped after cleanup, got:\n%s", string(restored))
	}
	if !strings.Contains(string(restored), "example.com/shop/user/api v0.0.0") {
		t.Fatalf("expected require preserved after cleanup, got:\n%s", string(restored))
	}
}
