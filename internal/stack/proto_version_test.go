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

func TestProtoReleaseAndWorkspaceSync(t *testing.T) {
	root := t.TempDir()
	passportDir := filepath.Join(root, "passport")
	chatDir := filepath.Join(root, "chat")
	writeMinimalService(t, passportDir, "passport", "example.com/agent/passport", []string{"http", "grpc-server", "registry"})
	writeMinimalService(t, chatDir, "chat", "example.com/agent/chat", []string{"http", "grpc-client", "registry"})

	if err := os.MkdirAll(filepath.Join(passportDir, "api"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(passportDir, "api", "go.mod"), []byte("module example.com/agent/passport/api\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Seed a legacy cross-repo replace in chat/go.mod to verify SyncWorkspaceProto strips it.
	legacyChatMod := "module example.com/agent/chat\n\ngo 1.26.11\n\nrequire example.com/agent/passport/api v0.0.0\n\nreplace example.com/agent/passport/api => ../passport/api\n"
	if err := os.WriteFile(filepath.Join(chatDir, "go.mod"), []byte(legacyChatMod), 0644); err != nil {
		t.Fatal(err)
	}

	// Initialize git in passport so proto status/release can inspect tags and dirty state.
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.org",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.org",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit(passportDir, "init", "-b", "main")
	runGit(passportDir, "config", "user.name", "Tester")
	runGit(passportDir, "config", "user.email", "tester@example.org")
	runGit(passportDir, "add", "-A")
	runGit(passportDir, "commit", "-q", "-m", "chore(init): initialize passport service")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Services: map[string]Service{
			"passport": {Path: "passport"},
			"chat":     {Path: "chat"},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Before any release: proto status reports unreleased, dirty=false.
	st, err := InspectProtoStatus(t.Context(), passportDir)
	if err != nil {
		t.Fatal(err)
	}
	if st.LatestTag != "" || st.Dirty || st.UnreleasedCommits != 1 {
		t.Fatalf("unexpected initial proto status: %+v", st)
	}

	// 2. Release first contract tag (defaults to api/v0.1.0).
	var buf bytes.Buffer
	if err := ReleaseProtoContract(t.Context(), passportDir, "", ProtoReleaseOptions{}, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "已为 example.com/agent/passport/api 创建 Proto 契约标签 api/v0.1.0。") {
		t.Fatalf("expected formatted Chinese release line in output:\n%s", buf.String())
	}

	// 3. Release a minor bump -> api/v0.2.0.
	buf.Reset()
	if err := ReleaseProtoContract(t.Context(), passportDir, "minor", ProtoReleaseOptions{}, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Created proto contract tag api/v0.2.0 for example.com/agent/passport/api.") {
		t.Fatalf("expected formatted English release line in output:\n%s", buf.String())
	}
	tag, ver, err := LatestProtoAPIVersion(passportDir)
	if err != nil || tag != "api/v0.2.0" || ver != "v0.2.0" {
		t.Fatalf("LatestProtoAPIVersion = (%q, %q, %v), want (api/v0.2.0, v0.2.0, nil)", tag, ver, err)
	}

	// 4. Workspace proto status detects legacy-replace in chat before sync.
	wsBefore, err := InspectWorkspaceProto(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(wsBefore.Consumers) != 1 || wsBefore.Consumers[0].Status != "legacy-replace" {
		t.Fatalf("expected legacy-replace consumer status, got %+v", wsBefore.Consumers)
	}

	// 5. SyncWorkspaceProto strips legacy replace, updates chat/go.mod to v0.2.0, and generates go.work.
	buf.Reset()
	if err := SyncWorkspaceProto(t.Context(), root, nil, false, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	chatModAfter, err := os.ReadFile(filepath.Join(chatDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(chatModAfter), "replace ") {
		t.Fatalf("chat/go.mod still has replace after sync:\n%s", string(chatModAfter))
	}
	if !strings.Contains(string(chatModAfter), "example.com/agent/passport/api v0.2.0") {
		t.Fatalf("chat/go.mod missing updated v0.2.0 require:\n%s", string(chatModAfter))
	}
	if ResolveStackGoWork(root) == "off" {
		t.Fatal("expected SyncWorkspaceProto to generate workspace go.work")
	}

	wsAfter, err := InspectWorkspaceProto(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(wsAfter.Consumers) != 1 || wsAfter.Consumers[0].Status != "up-to-date" {
		t.Fatalf("expected up-to-date consumer status after sync, got %+v", wsAfter.Consumers)
	}
}
