package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMakeRunPreparesFresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX make and shell fixture")
	}
	makePath, err := exec.LookPath("make")
	if err != nil {
		t.Skip("make unavailable")
	}
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := NewProject(pack, "greeter", "example.org/greeter", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFixture(t, dir, "Makefile", files["Makefile"].Data, 0644)
	writeFixture(t, dir, ".env.example", []byte("APP_NAME=greeter\n"), 0600)
	writeFixture(t, dir, "wire", []byte("#!/bin/sh\nset -e\ntest \"$*\" = ./internal/di\ntouch wired\n"), 0700)
	writeFixture(t, dir, "fresh", []byte("#!/bin/sh\nset -e\ntest -f wired\ntest \"$*\" = '-c dev-run.conf'\ncp var/tmp/.env observed\n"), 0700)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	checkRun := func(want string) {
		t.Helper()
		run := exec.Command(makePath, "run")
		run.Dir = dir
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("make run: %v\n%s", err, out)
		}
		got, err := os.ReadFile(filepath.Join(dir, "observed"))
		if err != nil || string(got) != want {
			t.Fatalf("Fresh environment = %q, want %q: %v", got, want, err)
		}
	}
	checkRun("APP_NAME=greeter\n")
	writeFixture(t, dir, ".env", []byte("APP_NAME=custom\n"), 0600)
	checkRun("APP_NAME=custom\n")
}

func TestMakeToolchainResolution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX make and shell fixture")
	}
	makePath, err := exec.LookPath("make")
	if err != nil {
		t.Skip("make unavailable")
	}
	pack, err := EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	project, err := NewProject(pack, "greeter", "example.org/greeter", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(project)
	if err != nil {
		t.Fatal(err)
	}

	makeFakeGo := func(t *testing.T, sdkDir, tag string) string {
		t.Helper()
		binDir := filepath.Join(sdkDir, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatal(err)
		}
		goBin := filepath.Join(binDir, "go")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"env\" ] && [ \"$2\" = \"GOROOT\" ]; then\n" +
			"  printf '%s\\n' \"" + sdkDir + "\"\n" +
			"  exit 0\n" +
			"fi\n" +
			"printf '%s|%s|%s\\n' \"" + tag + "\" \"$GOROOT\" \"$GOTOOLCHAIN\" > observed\n"
		if err := os.WriteFile(goBin, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		return goBin
	}

	// Setup a stack-like parent directory with a private .go/ SDK and a child service directory.
	stackDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(stackDir, "greeter")
	if err := os.MkdirAll(svcDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, svcDir, "Makefile", files["Makefile"].Data, 0644)
	writeFixture(t, svcDir, "go.mod", []byte("module example.org/greeter\n\ngo 1.26.11\n"), 0644)

	fallbackDir := t.TempDir()
	makeFakeGo(t, fallbackDir, "fallback")
	var baseEnv []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "GOROOT", "GO_ROOT", "GO", "GOTOOLCHAIN", "PATH":
			continue
		}
		baseEnv = append(baseEnv, entry)
	}
	baseEnv = append(baseEnv, "PATH="+filepath.Join(fallbackDir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

	runMakeTest := func(extraArgs ...string) string {
		t.Helper()
		_ = os.Remove(filepath.Join(svcDir, "observed"))
		cmd := exec.Command(makePath, append([]string{"test"}, extraArgs...)...)
		cmd.Dir = svcDir
		cmd.Env = baseEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("make test %v: %v\n%s", extraArgs, err, out)
		}
		b, err := os.ReadFile(filepath.Join(svcDir, "observed"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// 1. No local config, no stack .go/: falls back to system go with GOTOOLCHAIN=auto.
	if got := runMakeTest(); got != "fallback||auto\n" {
		t.Fatalf("fallback case: got %q, want %q", got, "fallback||auto\n")
	}

	// 2. Stack private .go/ SDK exists: auto-detected as an absolute GOROOT with GOTOOLCHAIN=local.
	stackSDK := filepath.Join(stackDir, ".go", "go1.26.11.darwin-arm64")
	makeFakeGo(t, stackSDK, "stack-sdk")
	if got := runMakeTest(); got != "stack-sdk|"+filepath.ToSlash(stackSDK)+"|local\n" {
		t.Fatalf("stack .go/ auto-detect: got %q, want %q", got, "stack-sdk|"+filepath.ToSlash(stackSDK)+"|local\n")
	}

	// 3. .goairix.local.mk records a user-selected local Go SDK: takes precedence over ../.go/.
	localBase, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	localSDK := filepath.Join(localBase, "go1.27.0")
	makeFakeGo(t, localSDK, "local-sdk")
	writeFixture(t, svcDir, localToolchainFile, []byte("GO_ROOT := "+filepath.ToSlash(localSDK)+"\n"), 0600)
	if got := runMakeTest(); got != "local-sdk|"+filepath.ToSlash(localSDK)+"|local\n" {
		t.Fatalf(".goairix.local.mk precedence: got %q", got)
	}

	// 4. Explicit CLI override make GO=... overrides .goairix.local.mk.
	explicitBase, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	explicitSDK := filepath.Join(explicitBase, "go1.28.0")
	explicitGo := makeFakeGo(t, explicitSDK, "explicit-go")
	if got := runMakeTest("GO=" + explicitGo); got != "explicit-go|"+explicitSDK+"|local\n" {
		t.Fatalf("explicit GO= override: got %q", got)
	}

	// 5. Missing/deleted GO_ROOT in .goairix.local.mk gracefully falls back to ../.go/.
	writeFixture(t, svcDir, localToolchainFile, []byte("GO_ROOT := /nonexistent/sdk\n"), 0600)
	if got := runMakeTest(); got != "stack-sdk|"+filepath.ToSlash(stackSDK)+"|local\n" {
		t.Fatalf("missing local SDK fallback: got %q", got)
	}
}
