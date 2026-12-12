package stack

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogsTargetValidationAndLocalTail(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: demo\nservices:\n  api:\n    path: ./api\n")
	writeTestFile(t, filepath.Join(root, ".goairix", "logs", "api.log"), "line1\nline2\nline3\n")

	var out bytes.Buffer
	if err := Logs(t.Context(), root, "api", LogOptions{Tail: "2"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "line2\nline3\n" {
		t.Fatalf("Logs tail=2 = %q, want line2\\nline3\\n", got)
	}

	out.Reset()
	if err := Logs(t.Context(), root, "", LogOptions{Tail: "1"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "[api] line3\n" {
		t.Fatalf("Aggregated logs = %q, want [api] line3\\n", got)
	}

	if err := Logs(t.Context(), root, "unknown", LogOptions{}, &out, &out); err == nil {
		t.Fatal("expected error for unknown target")
	}
	if err := Logs(t.Context(), root, "etcd", LogOptions{}, &out, &out); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected not-enabled error for etcd, got %v", err)
	}
}
