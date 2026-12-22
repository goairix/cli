package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestWorkspaceAgentDocsLifecycle(t *testing.T) {
	parent := t.TempDir()
	m := Manifest{
		SchemaVersion:  CurrentSchemaVersion,
		Name:           "agent",
		GoModulePrefix: "github.com/goairix/agent",
		Infra: &Infra{
			Etcd:     &EtcdInfra{Enabled: true, UI: true},
			Postgres: &PostgresInfra{Enabled: true},
			Redis:    &RedisInfra{Enabled: true},
		},
		Gateway: &Gateway{
			Enabled:    true,
			Path:       "./gateway",
			Listen:     "127.0.0.1:8080",
			Discovery:  "registry",
			ConfigMode: "etcd",
		},
	}
	if err := Init(parent, m); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "agent")

	// 1. stack init creates AGENTS.md, GEMINI.md, and CLAUDE.md.
	for _, ref := range []string{"GEMINI.md", "CLAUDE.md"} {
		data, err := os.ReadFile(filepath.Join(root, ref))
		if err != nil {
			t.Fatalf("missing %s: %v", ref, err)
		}
		if strings.TrimSpace(string(data)) != "@./AGENTS.md" {
			t.Fatalf("%s = %q, want @./AGENTS.md", ref, string(data))
		}
	}
	agentsPath := filepath.Join(root, "AGENTS.md")
	initial, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# agent 工作区指南", agentTopologyStart, agentTopologyEnd, "etcd-manager", "postgres", "redis", "暂未注册业务服务", "AI Agent 开发与联调守则", ".agents/skills/goairix-cli/SKILL.md", "goairix context --json", "禁止手改自动生成物"} {
		if !strings.Contains(string(initial), want) {
			t.Errorf("initial AGENTS.md missing %q", want)
		}
	}

	// User adds custom team notes outside the managed markers.
	const customNote = "\n## 团队自定义规则\n\n所有对外 HTTP 接口统一返回 trace_id。\n"
	if err := os.WriteFile(agentsPath, append(initial, []byte(customNote)...), 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Add two services via AddService -> topology table updates while preserving custom notes.
	passportDir := filepath.Join(root, "passport")
	chatDir := filepath.Join(root, "chat")
	writeMinimalService(t, passportDir, "passport", "github.com/goairix/agent/passport", []string{"http", "gateway", "grpc-server", "registry"})
	writeMinimalService(t, chatDir, "chat", "github.com/goairix/agent/chat", []string{"http", "gateway", "grpc-client", "registry"})
	if err := os.MkdirAll(filepath.Join(passportDir, "api"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(passportDir, "api", "go.mod"), []byte("module github.com/goairix/agent/passport/api\n\ngo 1.26.11\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := AddService(t.Context(), root, passportDir, "passport", false); err != nil {
		t.Fatal(err)
	}
	if err := AddService(t.Context(), root, chatDir, "chat", false); err != nil {
		t.Fatal(err)
	}

	afterAdd, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| `passport` |",
		"| `chat` |",
		"[`passport/AGENTS.md`](passport/AGENTS.md)",
		"[`chat/AGENTS.md`](chat/AGENTS.md)",
		"/api/passport/*",
		"/api/chat/*",
		"所有对外 HTTP 接口统一返回 trace_id。",
	} {
		if !strings.Contains(string(afterAdd), want) {
			t.Errorf("AGENTS.md after AddService missing %q", want)
		}
	}

	// 3. LinkPeerAPI updates gRPC call topology in AGENTS.md.
	var linkOut bytes.Buffer
	if err := LinkPeerAPI(t.Context(), root, "chat", "passport", LinkOptions{NoTidy: true}, locale.Chinese, &linkOut); err != nil {
		t.Fatal(err)
	}
	afterLink, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"chat -> passport [discovery (etcd)]",
		"| `chat` | `passport` | `discovery (etcd)` |",
		"所有对外 HTTP 接口统一返回 trace_id。",
	} {
		if !strings.Contains(string(afterLink), want) {
			t.Errorf("AGENTS.md after LinkPeerAPI missing %q", want)
		}
	}

	// 4. RemoveService updates AGENTS.md to remove chat.
	if err := RemoveService(t.Context(), root, "chat"); err != nil {
		t.Fatal(err)
	}
	afterRemove, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterRemove), "| `chat` |") {
		t.Errorf("AGENTS.md still lists removed service chat")
	}
	if !strings.Contains(string(afterRemove), "| `passport` |") || !strings.Contains(string(afterRemove), "所有对外 HTTP 接口统一返回 trace_id。") {
		t.Errorf("AGENTS.md lost passport or custom note after RemoveService")
	}
}
