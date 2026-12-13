package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestHelpCoversAllCommandSpecs(t *testing.T) {
	topCommands := childCommands("")
	for _, cmd := range topCommands {
		if cmd == "help" {
			continue
		}
		if !strings.Contains(usage, "goairix "+cmd) {
			t.Errorf("English usage missing top-level command %q:\n%s", cmd, usage)
		}
		if !strings.Contains(helpZH, "  "+cmd) {
			t.Errorf("Chinese helpZH missing top-level command %q:\n%s", cmd, helpZH)
		}
	}

	stackCommands := childCommands("stack")
	for _, sub := range stackCommands {
		if sub == "help" {
			continue
		}
		if !strings.Contains(stackUsage, sub) {
			t.Errorf("English stackUsage missing stack subcommand %q:\n%s", sub, stackUsage)
		}
		if !strings.Contains(stackHelpZH, "  "+sub) {
			t.Errorf("Chinese stackHelpZH missing stack subcommand %q:\n%s", sub, stackHelpZH)
		}
	}

	// Ensure proto subcommands are surfaced specifically on the proto help line and stale replace wording is gone.
	var protoZHLine string
	for line := range strings.SplitSeq(helpZH, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "proto ") {
			protoZHLine = line
			break
		}
	}
	for _, want := range []string{"status", "release"} {
		if !strings.Contains(protoAllUsage, want) || !strings.Contains(protoZHLine, want) {
			t.Errorf("proto help line missing subcommand %q (en=%q, zh=%q)", want, protoAllUsage, protoZHLine)
		}
	}
	if strings.Contains(stackHelpZH, "api replace") {
		t.Errorf("stackHelpZH still mentions deprecated api replace:\n%s", stackHelpZH)
	}
}

func TestModuleAndProtoFlagsBeforeName(t *testing.T) {
	// Dry-run validation should accept flags before positional name (even when failing on missing .goairix.yaml rather than usage).
	dir := t.TempDir()
	var out bytes.Buffer
	err := Run(t.Context(), dir, []string{"module", "add", "--dry-run", "orders"}, nil, &out, false)
	if err == nil {
		t.Fatal("expected missing project error in empty temp dir")
	}
	if strings.Contains(err.Error(), "usage:") {
		t.Fatalf("module add rejected --dry-run before positional name: %v", err)
	}

	out.Reset()
	err = Run(t.Context(), dir, []string{"proto", "new", "--dry-run", "invoice"}, nil, &out, false)
	if err == nil {
		t.Fatal("expected missing project error in empty temp dir")
	}
	if strings.Contains(err.Error(), "usage:") {
		t.Fatalf("proto new rejected --dry-run before positional name: %v", err)
	}
}
