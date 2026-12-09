package stack_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/cli"
	"github.com/goairix/cli/internal/stack"
	"github.com/goairix/cli/skills"
)

// Exercise the commands shipped to agents against a stack with a configuration center.
func TestSkillStackExamples(t *testing.T) {
	root := t.TempDir()
	const manifest = "schemaVersion: 1\nname: shop\nbackends: {shared: {driver: etcd, mode: managed, members: 1}}\nconfigCenter: {backend: shared, keyPrefix: /shop/config/}\n"
	if err := os.WriteFile(filepath.Join(root, stack.ManifestFile), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := cli.Run(t.Context(), root, args, nil, &out, false); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, &out)
		}
		return out.String()
	}
	// The examples use inline Markdown code and plain, unquoted CLI arguments.
	examples := strings.Split(skills.CLIGuide(), "`")
	var args []string
	for i := 1; i < len(examples); i += 2 {
		if strings.HasPrefix(examples[i], "goairix stack service new catalog ") {
			command := strings.Fields(examples[i])[1:]
			if slices.Contains(command, "--dry-run") {
				args = command
				break
			}
		}
	}
	if len(args) == 0 {
		t.Fatal("missing catalog creation preview in skill")
	}
	run(args...)
	run(slices.DeleteFunc(args, func(arg string) bool { return arg == "--dry-run" })...)
	m, err := stack.Load(root)
	if err != nil {
		t.Fatal(err)
	}

	planOutput := run("stack", "plan")
	t.Run("config publish", func(t *testing.T) {
		const key = "/shop/config/catalog"
		if m.Services["catalog"].ConfigKey != key || !strings.Contains(planOutput, key) {
			t.Fatalf("catalog has no publishable configuration binding: %+v", m.Services["catalog"])
		}
	})
	t.Run("fresh stack checkout", func(t *testing.T) {
		fresh := t.TempDir()
		plan, err := stack.PreviewPlan(fresh, m)
		if err != nil || len(plan.Services) != 1 {
			t.Fatalf("fresh checkout plan: %v, %v", plan.Services, err)
		}
		s := plan.Services[0]
		if !s.PendingClone || s.Binding.Branch == "" || s.Binding.Repo == "" || s.Binding.Path != "catalog" {
			t.Fatalf("missing stack-local checkout and Git source: %+v", s)
		}
	})
	t.Run("grpc contract and service tests", func(t *testing.T) {
		if !slices.Contains(examples, "make test") {
			t.Fatal("missing make test in skill")
		}
		cmd := exec.CommandContext(t.Context(), "make", "test")
		cmd.Dir = filepath.Join(root, "catalog")
		b, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(b, []byte("/catalog/api/")) || !bytes.Contains(b, []byte("/catalog/internal/")) {
			t.Fatalf("make test must exercise both modules: %v\n%s", err, b)
		}
	})
}
