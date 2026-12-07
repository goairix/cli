package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedGoSDKReachesDirectAndNestedCommands(t *testing.T) {
	sdk, dir := t.TempDir(), t.TempDir()
	bin := filepath.Join(sdk, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$GOROOT $GOTOOLCHAIN $GOWORK\" >> sdk.log\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOROOT", "/default/sdk")
	t.Setenv("GOTOOLCHAIN", "go1.25.6")
	if err := goSDK(sdk).run(t.Context(), dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := goSDK(sdk).run(t.Context(), dir, "/bin/sh", "-c", "go"); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "sdk.log"))
	if err != nil || string(log) != strings.Repeat(sdk+" local off\n", 2) ||
		os.Getenv("GOROOT") != "/default/sdk" || os.Getenv("GOTOOLCHAIN") != "go1.25.6" {
		t.Fatalf("unexpected child or parent environment: %q, %v", log, err)
	}
}
