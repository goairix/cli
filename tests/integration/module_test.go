package integration

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise the public CLI on a generated project, including Wire's analysis of the new provider set.
func TestAddBusinessModule(t *testing.T) {
	parent := t.TempDir()
	bin := filepath.Join(parent, "goairix")
	runAt(t, "../..", "go", "build", "-o", bin, "./cmd/goairix")
	const mod = "corp.example/orders/v2"
	runAt(t, parent, bin, "new", "orders", "--go-module", mod, "--components", "http,grpc-server,websocket,mq")
	root := filepath.Join(parent, "orders")
	// Model an existing project with a customized route and staged changes.
	router := filepath.Join(root, "internal/interfaces/http/router/router.go")
	before := append(fileBytes(t, router), []byte("\n// Locally maintained routes.\n")...)
	putBytes(t, router, before)
	runAt(t, root, "git", "add", "-A")
	index := fileBytes(t, filepath.Join(root, ".git/index"))
	preview := strings.Fields(runAt(t, root, bin, "module", "add", "user", "--dry-run"))
	if !slices.IsSorted(preview) || len(preview) == 0 {
		t.Fatal("invalid preview", preview)
	}
	if got := runAt(t, root, bin, "module", "add", "user"); !slices.Equal(preview, strings.Fields(got)) {
		t.Fatal("apply differed from preview", got)
	}
	if !bytes.Equal(index, fileBytes(t, filepath.Join(root, ".git/index"))) {
		t.Fatal("changed Git index")
	}
	runAt(t, root, "git", "diff", "--exit-code") // Includes existing routing, RPC registry, Wire, module graph and project lock.
	created := strings.Fields(runAt(t, root, "git", "ls-files", "--others", "--exclude-standard"))
	if !slices.Equal(preview, created) {
		t.Fatalf("preview: %v; created: %v", preview, created)
	}
	for _, name := range created {
		if strings.HasSuffix(name, ".proto") {
			t.Fatalf("generated a public contract: %s", name)
		}
	}
	// A declaration can collide even if the developer used a different filename.
	for _, local := range []string{"local.go", "local_test.go"} {
		file := filepath.Join(root, "internal/di/modules", local)
		putBytes(t, file, []byte("package modules\nvar PaymentModuleSet = 1\n"))
		before := trackedAndUntracked(t, root)
		cmd := exec.CommandContext(t.Context(), bin, "module", "add", "payment")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("PaymentModuleSet redeclared")) {
			t.Fatalf("expected provider conflict, got %v: %s", err, out)
		}
		assertSameProject(t, before, trackedAndUntracked(t, root))
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}

	// The public service contracts accept replacement implementations and constructors expose the interfaces to Wire.
	putBytes(t, filepath.Join(root, "internal/di/modules/contracts_test.go"), []byte(`package modules_test
import (
 app "`+mod+`/internal/application/user/service"
 domain "`+mod+`/internal/domain/user/service"
 handler "`+mod+`/internal/interfaces/http/handler/user"
)
var _ func() domain.UserDomainService = domain.NewUserDomainService
var _ func(domain.UserDomainService) app.UserApplicationService = app.NewUserApplicationService
var _ func(app.UserApplicationService) *handler.Handler = handler.NewHandler
type appDecorator struct{ app.UserApplicationService }
type domainDecorator struct{ domain.UserDomainService }
var _ app.UserApplicationService = appDecorator{}
var _ domain.UserDomainService = domainDecorator{}
`))
	check := filepath.Join(root, "internal/wirecheck")
	if err := os.Mkdir(check, 0755); err != nil {
		t.Fatal(err)
	}
	putBytes(t, filepath.Join(check, "wire.go"), []byte(`//go:build wireinject

package wirecheck
import (
 "github.com/google/wire"
 "`+mod+`/internal/di/modules"
 event "`+mod+`/internal/application/user/event/handler"
 "`+mod+`/internal/interfaces/http/handler/user"
 "`+mod+`/internal/interfaces/grpc/service"
 ws "`+mod+`/internal/interfaces/websocket/user"
)
func HTTP() *user.Handler { wire.Build(modules.UserModuleSet); return nil }
func GRPC() *service.UserService { wire.Build(modules.UserModuleSet); return nil }
func Event() *event.Handler { wire.Build(modules.UserModuleSet); return nil }
func WebSocket() *ws.Handler { wire.Build(modules.UserModuleSet); return nil }
`))
	wire := strings.TrimSpace(runAt(t, root, "./scripts/tools/resolve.sh", "wire"))
	runAt(t, root, wire, "./internal/wirecheck")
	graph := string(fileBytes(t, filepath.Join(check, "wire_gen.go")))
	for _, ctor := range []string{"NewUserDomainService", "NewUserApplicationService", "NewHandler", "NewUserService"} {
		if !strings.Contains(graph, ctor+"(") {
			t.Errorf("missing Wire constructor %s", ctor)
		}
	}
	runAt(t, root, "go", "test", "-mod=readonly", "./...")
	runAt(t, root, bin, "module", "add", "billing")
}
