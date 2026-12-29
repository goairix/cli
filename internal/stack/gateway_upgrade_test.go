package stack

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func initGatewayFixtureRepo(t *testing.T, dir string, files map[string]string, tag string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitExec := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	gitExec("init", "-b", "main")
	gitExec("config", "user.name", "Test")
	gitExec("config", "user.email", "test@example.com")
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitExec("add", "-A")
	gitExec("commit", "-qm", "chore: initial gateway "+tag)
	if tag != "" {
		gitExec("tag", tag)
	}
	return gitExec("rev-parse", "HEAD")
}

func commitGatewayFiles(t *testing.T, dir string, files map[string]string, msg, tag string) string {
	t.Helper()
	gitExec := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitExec("add", "-A")
	gitExec("commit", "-qm", msg)
	if tag != "" {
		gitExec("tag", tag)
	}
	return gitExec("rev-parse", "HEAD")
}

func setupGatewayStack(t *testing.T, upstreamFiles, upstreamV2Files map[string]string) (wsRoot, gwDir, upstreamDir, v1SHA, v2SHA string) {
	t.Helper()
	base := t.TempDir()
	upstreamDir = filepath.Join(base, "upstream-gateway")
	v1SHA = initGatewayFixtureRepo(t, upstreamDir, upstreamFiles, "v0.4.1")

	wsRoot = filepath.Join(base, "ws")
	if err := Init(base, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "ws",
		Gateway: &Gateway{
			Enabled:   true,
			Path:      "./gateway",
			Listen:    "127.0.0.1:8080",
			Discovery: "static",
		},
	}); err != nil {
		t.Fatal(err)
	}

	gwDir = filepath.Join(wsRoot, "gateway")
	cmd := exec.Command("git", "clone", "--quiet", upstreamDir, gwDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git clone failed: %v\n%s", err, string(out))
	}
	for _, kv := range [][2]string{{"user.name", "Test"}, {"user.email", "test@example.com"}} {
		c := exec.Command("git", "config", kv[0], kv[1])
		c.Dir = gwDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git config %s failed: %v\n%s", kv[0], err, string(out))
		}
	}

	// Advance upstream to v1.0.0 AFTER cloning gwDir so gwDir starts behind upstream.
	v2SHA = commitGatewayFiles(t, upstreamDir, upstreamV2Files, "feat: upgrade to v1.0.0", "v1.0.0")
	return wsRoot, gwDir, upstreamDir, v1SHA, v2SHA
}

func TestUpgradeGatewayFastForwardAndUpToDate(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc Version() string { return \"v0.4.1\" }\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"v1.0.0\" }\nfunc main() {}\n",
	}
	wsRoot, gwDir, upstreamDir, v1SHA, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}

	// 1. Dry-run should preview fast-forward without changing HEAD.
	var buf bytes.Buffer
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, DryRun: true}, locale.English, &buf, target); err != nil {
		t.Fatalf("dry-run failed: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "would fast-forward to v1.0.0") {
		t.Fatalf("expected fast-forward dry-run notice, got:\n%s", buf.String())
	}
	head, err := runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if err != nil || head != v1SHA {
		t.Fatalf("dry-run mutated HEAD: got %s want %s", head, v1SHA)
	}

	// 1b. Non-interactive apply without --yes must refuse writes after passing pre-flight.
	buf.Reset()
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}}, locale.English, &buf, target); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected non-interactive confirmation error, got: %v", err)
	}
	head, _ = runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != v1SHA {
		t.Fatalf("non-interactive refusal mutated HEAD: got %s want %s", head, v1SHA)
	}

	// 1c. Declining interactive confirmation must cancel with zero mutations.
	buf.Reset()
	var confirmedTargets []string
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{
		Targets: []string{"gateway"},
		Confirm: func(ready []string) (bool, error) {
			confirmedTargets = append([]string(nil), ready...)
			return false, nil
		},
	}, locale.English, &buf, target); err != nil {
		t.Fatalf("declined confirmation returned error: %v", err)
	}
	if len(confirmedTargets) != 1 || confirmedTargets[0] != "gateway" {
		t.Fatalf("expected Confirm called with [gateway], got %v", confirmedTargets)
	}
	if !strings.Contains(buf.String(), "cancelled") {
		t.Fatalf("expected cancel message, got:\n%s", buf.String())
	}
	head, _ = runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != v1SHA {
		t.Fatalf("declined confirmation mutated HEAD: got %s want %s", head, v1SHA)
	}

	// 2. Real upgrade (confirmed via AutoConfirm) should fast-forward and pass `go build ./...`.
	buf.Reset()
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{AutoConfirm: true}, locale.English, &buf, target); err != nil {
		t.Fatalf("upgrade failed: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "fast-forwarding to v1.0.0") {
		t.Fatalf("expected fast-forwarding message, got:\n%s", buf.String())
	}
	head, err = runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if err != nil || head != v2SHA {
		t.Fatalf("HEAD after fast-forward = %s, want %s", head, v2SHA)
	}

	// 3. Re-running with unreachable repo URL should report up to date completely offline (and need no confirmation).
	buf.Reset()
	offlineTarget := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: "https://invalid.local/unreachable.git"}
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}}, locale.English, &buf, offlineTarget); err != nil {
		t.Fatalf("offline up-to-date check failed: %v", err)
	}
	if !strings.Contains(buf.String(), "up to date (v1.0.0)") {
		t.Fatalf("expected up to date message, got:\n%s", buf.String())
	}
}

func TestUpgradeGatewayForkCleanThreeWayMerge(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc Version() string { return \"v0.4.1\" }\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"v1.0.0\" }\nfunc main() {}\n",
	}
	wsRoot, gwDir, upstreamDir, _, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	// Add a custom auth plugin commit on the local fork (non-overlapping file).
	commitGatewayFiles(t, gwDir, map[string]string{
		"custom_auth.go": "package main\n\nfunc CustomAuth() string { return \"grpc-jwt\" }\n",
	}, "feat(auth): add custom grpc-jwt plugin", "")
	// Ensure user's global/local `merge.ff=only` config does not break clean 3-way fork merges.
	if _, err := runGitOutput(t.Context(), gwDir, "config", "merge.ff", "only"); err != nil {
		t.Fatal(err)
	}

	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}

	// Dry-run should report clean 3-way merge without creating a merge commit.
	var buf bytes.Buffer
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, DryRun: true}, locale.English, &buf, target); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !strings.Contains(buf.String(), "clean 3-way merge") {
		t.Fatalf("expected clean 3-way merge dry-run notice, got:\n%s", buf.String())
	}

	// Apply (via interactive Confirm returning true) should cleanly merge and preserve both upstream v1.0.0 and custom_auth.go.
	buf.Reset()
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{
		Targets: []string{"gateway"},
		Confirm: func(ready []string) (bool, error) { return true, nil },
	}, locale.English, &buf, target); err != nil {
		t.Fatalf("3-way merge upgrade failed: %v\n%s", err, buf.String())
	}
	if !gitIsAncestor(t.Context(), gwDir, v2SHA, "HEAD") {
		t.Fatal("expected upstream v1.0.0 commit to be an ancestor of HEAD after 3-way merge")
	}
	if _, err := os.Stat(filepath.Join(gwDir, "custom_auth.go")); err != nil {
		t.Fatalf("custom_auth.go was lost after merge: %v", err)
	}
}

func TestUpgradeGatewayForkConflictLeavesRepoUntouched(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc Version() string { return \"v0.4.1\" }\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"v1.0.0\" }\nfunc main() {}\n",
	}
	wsRoot, gwDir, upstreamDir, _, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	forkHEAD := commitGatewayFiles(t, gwDir, map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"fork-custom\" }\nfunc main() {}\n",
	}, "feat: customize Version", "")

	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}
	var buf bytes.Buffer
	err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, AutoConfirm: true}, locale.English, &buf, target)
	if err == nil {
		t.Fatal("expected conflict error on incompatible fork edit")
	}
	if !strings.Contains(buf.String(), "main.go") || !strings.Contains(buf.String(), "Merge manually") {
		t.Fatalf("expected conflict output naming main.go and manual merge hint, got:\n%s\nerr=%v", buf.String(), err)
	}

	// Working tree and HEAD must be completely untouched.
	head, _ := runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != forkHEAD {
		t.Fatalf("HEAD changed after conflict: got %s want %s", head, forkHEAD)
	}
	if status, _ := runGitOutput(t.Context(), gwDir, "status", "--porcelain"); status != "" {
		t.Fatalf("working tree dirty after conflict:\n%s", status)
	}
	if _, err := os.Stat(filepath.Join(gwDir, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatal("expected no MERGE_HEAD left behind after conflict")
	}
}

func TestUpgradeGatewayBuildFailureRollsBack(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"api.go":       "package main\n\nfunc Greet(name string) string { return name }\n",
		"main.go":      "package main\n\nfunc main() { _ = Greet(\"ok\") }\n",
	}
	// Upstream changes Greet signature cleanly in api.go (no git conflict with custom.go).
	v2Files := map[string]string{
		"api.go":  "package main\n\nfunc Greet(name string, count int) string { return name }\n",
		"main.go": "package main\n\nfunc main() { _ = Greet(\"ok\", 1) }\n",
	}
	wsRoot, gwDir, upstreamDir, _, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	forkHEAD := commitGatewayFiles(t, gwDir, map[string]string{
		"custom.go": "package main\n\nfunc customCall() string { return Greet(\"fork\") }\n",
	}, "feat: call Greet from custom.go", "")

	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}
	var buf bytes.Buffer
	err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, AutoConfirm: true}, locale.English, &buf, target)
	if err == nil {
		t.Fatal("expected build failure after semantic breaking change")
	}
	if !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback notice in error, got: %v", err)
	}
	head, _ := runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != forkHEAD {
		t.Fatalf("expected HEAD rolled back to %s, got %s", forkHEAD, head)
	}
	if status, _ := runGitOutput(t.Context(), gwDir, "status", "--porcelain"); status != "" {
		t.Fatalf("working tree dirty after rollback:\n%s", status)
	}
}

func TestUpgradeGatewaySafetyGuards(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc main() { _ = 1 }\n",
	}
	wsRoot, gwDir, upstreamDir, _, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}

	// Dirty working tree must be rejected cleanly.
	if err := os.WriteFile(filepath.Join(gwDir, "gateway.yaml"), []byte("server:\n  listen: \":9999\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, AutoConfirm: true}, locale.English, &buf, target)
	if err == nil || !strings.Contains(buf.String(), "uncommitted changes") {
		t.Fatalf("expected dirty working tree error, got err=%v out=%s", err, buf.String())
	}

	// Explicitly targeting gateway when gateway is disabled must fail clearly.
	noGWBase := t.TempDir()
	noGWRoot := filepath.Join(noGWBase, "ws")
	if err := Init(noGWBase, Manifest{SchemaVersion: CurrentSchemaVersion, Name: "ws"}); err != nil {
		t.Fatal(err)
	}
	err = runWorkspaceUpgradeWithGatewayTarget(t.Context(), noGWRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, DryRun: true}, locale.English, &buf, target)
	if err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected gateway not enabled error, got: %v", err)
	}

	// Detached HEAD must be rejected cleanly.
	if _, err := runGitOutput(t.Context(), gwDir, "checkout", "--", "gateway.yaml"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGitOutput(t.Context(), gwDir, "checkout", "--detach", "HEAD"); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	err = runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, AutoConfirm: true}, locale.English, &buf, target)
	if err == nil || !strings.Contains(buf.String(), "detached") {
		t.Fatalf("expected detached HEAD error, got err=%v out=%s", err, buf.String())
	}

	// A non-git gateway directory nested inside a parent git workspace must be skipped
	// and never operate on the parent workspace repo.
	nestedBase := t.TempDir()
	nestedRoot := filepath.Join(nestedBase, "ws")
	if err := Init(nestedBase, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "ws",
		Gateway: &Gateway{
			Enabled:   true,
			Path:      "./gateway",
			Listen:    "127.0.0.1:8080",
			Discovery: "static",
		},
	}); err != nil {
		t.Fatal(err)
	}
	nestedGW := filepath.Join(nestedRoot, "gateway")
	if err := os.MkdirAll(nestedGW, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedGW, "gateway.yaml"), []byte("server:\n  listen: \":8080\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initGatewayFixtureRepo(t, nestedRoot, map[string]string{"README.md": "# parent ws\n"}, "")

	buf.Reset()
	if err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), nestedRoot, WorkspaceUpgradeOptions{Targets: []string{"gateway"}, AutoConfirm: true}, locale.English, &buf, target); err != nil {
		t.Fatalf("expected nested non-standalone gateway to skip cleanly, got error: %v", err)
	}
	if !strings.Contains(buf.String(), "not a standalone git repository") {
		t.Fatalf("expected standalone git repository skip message, got:\n%s", buf.String())
	}
}

func TestUpgradePreFlightAbortsAllWhenOneTargetFails(t *testing.T) {
	t.Setenv("GOAIRIX_TEMPLATE_BASE_URL", "http://127.0.0.1:1")
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc Version() string { return \"v0.4.1\" }\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"v1.0.0\" }\nfunc main() {}\n",
	}
	wsRoot, gwDir, upstreamDir, v1SHA, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	// Add a service with a broken .goairix.yaml so its pre-flight fails while gateway is ready to fast-forward.
	brokenSvcDir := filepath.Join(wsRoot, "broken")
	if err := os.MkdirAll(filepath.Join(brokenSvcDir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenSvcDir, "configs", "config.yaml"), []byte("app:\n  name: broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenSvcDir, "go.mod"), []byte("module example.com/ws/broken\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenSvcDir, ".goairix.yaml"), []byte("schema_version: 1\ncli_version: v0.0.1\nname: broken\nmodule: example.com/ws/broken\ncomponents:\n  - http\ntemplate:\n  version: v0.0.1\n  sha256: 0000000000000000000000000000000000000000000000000000000000000000\n  app_commit: 0000000000000000000000000000000000000000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddService(t.Context(), wsRoot, "broken", "broken", false); err != nil {
		t.Fatal(err)
	}

	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}
	var buf bytes.Buffer
	err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{AutoConfirm: true}, locale.English, &buf, target)
	if err == nil {
		t.Fatal("expected pre-flight failure when broken service fails")
	}
	out := buf.String()
	// Both broken failure AND gateway readiness AND selective-upgrade hint must appear in output!
	for _, want := range []string{
		"broken: FAILED",
		"gateway: would fast-forward to v1.0.0",
		"goairix stack upgrade gateway",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in pre-flight output:\n%s", want, out)
		}
	}
	if !strings.Contains(err.Error(), "no files were modified") {
		t.Errorf("expected no files were modified in error, got: %v", err)
	}
	// Gateway MUST NOT have been modified because pre-flight aborted everything!
	head, _ := runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != v1SHA {
		t.Fatalf("gateway was mutated despite another target failing pre-flight: got %s want %s", head, v1SHA)
	}
}

func TestUpgradeGatewayTOCTOUAbortsIfModifiedDuringConfirmation(t *testing.T) {
	v1Files := map[string]string{
		"go.mod":       "module example.com/gateway\n\ngo 1.26.0\n",
		"gateway.yaml": "server:\n  listen: \":8080\"\n",
		"main.go":      "package main\n\nfunc Version() string { return \"v0.4.1\" }\nfunc main() {}\n",
	}
	v2Files := map[string]string{
		"main.go": "package main\n\nfunc Version() string { return \"v1.0.0\" }\nfunc main() {}\n",
	}
	wsRoot, gwDir, upstreamDir, v1SHA, v2SHA := setupGatewayStack(t, v1Files, v2Files)
	target := gatewayUpgradeTarget{Version: "v1.0.0", Commit: v2SHA, Repo: upstreamDir}

	const userEdit = "server:\n  listen: \":9999\"\n"
	var buf bytes.Buffer
	err := runWorkspaceUpgradeWithGatewayTarget(t.Context(), wsRoot, WorkspaceUpgradeOptions{
		Targets: []string{"gateway"},
		Confirm: func([]string) (bool, error) {
			// Simulate user editing gateway.yaml while the confirmation prompt is open.
			if werr := os.WriteFile(filepath.Join(gwDir, "gateway.yaml"), []byte(userEdit), 0o644); werr != nil {
				return false, werr
			}
			return true, nil
		},
	}, locale.English, &buf, target)
	if err == nil || !strings.Contains(err.Error(), "changed during confirmation") {
		t.Fatalf("expected TOCTOU abort error, got: %v", err)
	}
	head, _ := runGitOutput(t.Context(), gwDir, "rev-parse", "HEAD")
	if head != v1SHA {
		t.Fatalf("expected HEAD unchanged (%s), got %s", v1SHA, head)
	}
	got, _ := os.ReadFile(filepath.Join(gwDir, "gateway.yaml"))
	if string(got) != userEdit {
		t.Fatalf("user edit made during confirmation was overwritten: got %q", string(got))
	}
}
