package scaffold

import (
	"strings"
	"testing"
)

func TestInjectModuleSet(t *testing.T) {
	t.Run("appends to existing ModulesSet", func(t *testing.T) {
		src := []byte(`package di

import (
	"github.com/google/wire"

	"example.com/app/internal/di/modules"
)

// ModulesSet 汇总各业务模块的 Wire provider set。
var ModulesSet = wire.NewSet(
	modules.HelloModuleSet,
)
`)
		out, changed, err := injectModuleSet(src, "modules", "UserModuleSet")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		got := string(out)
		if !strings.Contains(got, "modules.HelloModuleSet,") || !strings.Contains(got, "modules.UserModuleSet,") {
			t.Fatalf("unexpected output:\n%s", got)
		}
		// Idempotent when called a second time.
		_, changed2, err := injectModuleSet(out, "modules", "UserModuleSet")
		if err != nil || changed2 {
			t.Fatalf("expected idempotent second call: changed=%v err=%v", changed2, err)
		}
	})

	t.Run("empty wire.NewSet", func(t *testing.T) {
		src := []byte("package di\n\nimport \"github.com/google/wire\"\n\nvar ModulesSet = wire.NewSet()\n")
		out, changed, err := injectModuleSet(src, "modules", "OrderModuleSet")
		if err != nil || !changed || !strings.Contains(string(out), "modules.OrderModuleSet,") {
			t.Fatalf("changed=%v err=%v out=%s", changed, err, out)
		}
	})

	t.Run("gracefully skips custom module.go", func(t *testing.T) {
		src := []byte("package di\n\nvar Custom = 1\n")
		_, changed, err := injectModuleSet(src, "modules", "OrderModuleSet")
		if err != nil || changed {
			t.Fatalf("expected graceful skip, got changed=%v err=%v", changed, err)
		}
	})
}
