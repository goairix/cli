package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/locale"
)

func TestOpenTargetsAndShellCommands(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "passport"), "passport", "example.com/agent/passport", []string{"http", "database"})
	if err := os.WriteFile(filepath.Join(root, "passport", "configs", "config.yaml"), []byte("app:\n  name: passport\ndatabase:\n  driver: postgres\n  database: passport_db\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeMinimalGateway(t, filepath.Join(root, "gateway"))

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra: &Infra{
			Etcd:     &EtcdInfra{Enabled: true, UI: true},
			Postgres: &PostgresInfra{Enabled: true, Port: 15432, Username: "dev", Password: "secret"},
			MySQL:    &MySQLInfra{Enabled: true, External: true, Host: "10.0.0.5", Port: 3307, Username: "app", Password: "pw"},
			Redis:    &RedisInfra{Enabled: true, Port: 16379, Password: "rpass"},
			RabbitMQ: &RabbitMQInfra{Enabled: true, Port: 15670, UIPort: 15672},
			MinIO:    &MinIOInfra{Enabled: true, Port: 19000, UIPort: 19001},
		},
		Gateway: &Gateway{Enabled: true, Path: "./gateway", Listen: "127.0.0.1:8080"},
		Services: map[string]Service{
			"passport": {Path: "./passport", Route: &Route{Prefix: "/api/passport", StripPrefix: true}},
		},
	}
	raw, err := marshalYAML2(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), raw, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".goairix", "etcd-manager"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".goairix", "etcd-manager", "admin-password"), []byte("adm123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(composeFilePath(root), []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Test OpenUI list mode
	var buf bytes.Buffer
	if err := OpenUI(t.Context(), root, "", true, locale.Chinese, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"gateway", "etcd", "adm123", "rabbitmq", "http://127.0.0.1:15672", "minio", "http://127.0.0.1:19001"} {
		if !strings.Contains(out, want) {
			t.Errorf("OpenUI list missing %q:\n%s", want, out)
		}
	}

	// Test OpenUI single target with noBrowser
	buf.Reset()
	if err := OpenUI(t.Context(), root, "etcd-manager", true, locale.English, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "admin / adm123") {
		t.Fatalf("OpenUI etcd missing credentials:\n%s", buf.String())
	}

	// Test ResolveShellCommand for local postgres with service alias (auto DB selection)
	pgSpec, err := ResolveShellCommand(root, "postgres", "passport", true)
	if err != nil {
		t.Fatal(err)
	}
	if pgSpec.Binary != "docker" || pgSpec.Database != "passport_db" {
		t.Fatalf("unexpected pg spec: %+v", pgSpec)
	}
	if !slices.Contains(pgSpec.Args, "psql") || !slices.Contains(pgSpec.Args, "passport_db") || !slices.Contains(pgSpec.Args, "PGPASSWORD=secret") {
		t.Fatalf("unexpected pg args: %v", pgSpec.Args)
	}

	// Test ResolveShellCommand for external mysql
	mySpec, err := ResolveShellCommand(root, "mysql", "passport", false)
	if err != nil {
		t.Fatal(err)
	}
	if mySpec.Binary != "mysql" || !slices.Contains(mySpec.Args, "10.0.0.5") || !slices.Contains(mySpec.Args, "3307") {
		t.Fatalf("unexpected external mysql spec: %+v", mySpec)
	}

	// Test ResolveShellCommand for local redis with password
	rdSpec, err := ResolveShellCommand(root, "redis", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if rdSpec.Binary != "docker" || !slices.Contains(rdSpec.Args, "-T") || !slices.Contains(rdSpec.Args, "rpass") {
		t.Fatalf("unexpected redis spec: %+v", rdSpec)
	}
}
