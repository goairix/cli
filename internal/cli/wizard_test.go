package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestWizardMatchesFlags(t *testing.T) {
	root := t.TempDir()
	var interactive, scripted bytes.Buffer
	if err := Run(t.Context(), root, []string{"new", "greeter", "--dry-run"}, strings.NewReader("corp.example/demo/v2\n\n"), &interactive, true); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), root, []string{"new", "greeter", "--go-module", "corp.example/demo/v2", "--components", "base", "--dry-run"}, strings.NewReader(""), &scripted, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(interactive.String(), scripted.String()) {
		t.Fatalf("interactive and flags produced different previews")
	}
	if err := Run(t.Context(), root, []string{"new", "greeter", "--dry-run"}, strings.NewReader(""), &scripted, false); err == nil || strings.Contains(err.Error(), "--components") || !strings.Contains(err.Error(), "--go-module") {
		t.Fatalf("missing non-interactive options: %v", err)
	}
}

func TestNewComponentSelections(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"", "health, http"},
		{"base", "health, http"},
		{"base,redis,http", "health, http, redis"},
		{"http", "http"},
		{"full", "config-center, database, gateway, grpc-client, grpc-server, health, http, mq, observability, redis, registry, storage, websocket"},
		{"full,http", "config-center, database, gateway, grpc-client, grpc-server, health, http, mq, observability, redis, registry, storage, websocket"},
	} {
		t.Run(tc.want+"_"+tc.value, func(t *testing.T) {
			var out bytes.Buffer
			args := []string{"new", "auth", "--go-module", "hxsyai.com/cloud/auth", "--dry-run"}
			if tc.value != "" {
				args = append(args, "--components="+tc.value)
			}
			if err := Run(t.Context(), t.TempDir(), args, nil, &out, false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Components: "+tc.want+"\n") {
				t.Errorf("expected resolved components %q", tc.want)
			}
		})
	}
}
