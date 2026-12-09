package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSelectedGoSDKReachesDirectAndNestedCommands(t *testing.T) {
	if os.Getenv("GOAIRIX_TEST_SDK_CHILD") == "1" {
		log, err := os.OpenFile("sdk.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintln(log, os.Getenv("GOROOT"), os.Getenv("GOTOOLCHAIN"), os.Getenv("GOWORK"))
		if closeErr := log.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		return
	}
	sdk, dir := filepath.Join(t.TempDir(), "测试 SDK"), t.TempDir()
	bin := filepath.Join(sdk, "bin")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	writeFixture(t, bin, goName, program, 0700)
	const child = "-test.run=^TestSelectedGoSDKReachesDirectAndNestedCommands$"
	writeFixture(t, dir, "nested script.sh", []byte("#!/bin/sh\nexec go '"+child+"'\n"), 0700)
	t.Setenv("GOAIRIX_TEST_SDK_CHILD", "1")
	t.Setenv("GOROOT", "/default/sdk")
	t.Setenv("GOTOOLCHAIN", "go1.25.6")
	if err := goSDK(sdk).run(t.Context(), dir, "go", child); err != nil {
		t.Fatal(err)
	}
	if err := goSDK(sdk).script(t.Context(), dir, filepath.Join(dir, "nested script.sh")); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "sdk.log"))
	if err != nil || string(log) != strings.Repeat(sdk+" local off\n", 2) ||
		os.Getenv("GOROOT") != "/default/sdk" || os.Getenv("GOTOOLCHAIN") != "go1.25.6" {
		t.Fatalf("unexpected child or parent environment: %q, %v", log, err)
	}
}
