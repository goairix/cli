package stack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goairix/cli/internal/scaffold"
)

func TestResolvePortsAndSynthesizeServiceConfig(t *testing.T) {
	root := t.TempDir()
	orderDir := filepath.Join(root, "order")
	userDir := filepath.Join(root, "user")

	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	writeFixture := func(dir, name, mod string, comps []string) {
		t.Helper()
		p, err := scaffold.NewProject(pack, name, mod, comps)
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
			writeTestFile(t, filepath.Join(dir, f), string(files[f].Data))
		}
	}
	writeFixture(orderDir, "order", "example.com/shop/order", []string{"http", "grpc-client", "config-center"})
	writeFixture(userDir, "user", "example.com/shop/user", []string{"grpc-server", "health"})
	writeTestFile(t, filepath.Join(root, "local", "order.override.yaml"), "hello:\n  max_name_runes: 128\n")
	writeTestFile(t, filepath.Join(root, "local", "order.env"), "# comment\nFOO=bar\nexport QUOTED=\"hello world\"\n")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "shop-dev",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Gateway:       &Gateway{Enabled: true, Listen: "127.0.0.1:18080", Discovery: "static"},
		Services: map[string]Service{
			"order": {
				Path:         "order",
				Route:        &Route{Prefix: "/api/order", StripPrefix: true},
				ConfigMode:   "etcd",
				EnvFile:      "local/order.env",
				OverrideFile: "local/order.override.yaml",
				GRPCClients:  map[string]GRPCTarget{"user": {Target: "user"}},
			},
			"user": {
				Path:  "user",
				Ports: &ServicePorts{GRPC: 13123},
			},
		},
	}
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: shop-dev\n")

	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports1, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		t.Fatal(err)
	}
	if ports1.Services["user"].GRPC != 13123 {
		t.Fatalf("expected explicit grpc port 13123, got %d", ports1.Services["user"].GRPC)
	}
	if ports1.Services["order"].HTTP == 0 || ports1.Services["order"].HTTP == 18080 {
		t.Fatalf("unexpected auto HTTP port: %d", ports1.Services["order"].HTTP)
	}
	// Second resolution must reuse persisted ports.
	ports2, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		t.Fatal(err)
	}
	if ports2.Services["order"].HTTP != ports1.Services["order"].HTTP || ports2.Etcd != ports1.Etcd {
		t.Fatalf("ports changed across resolves: %+v vs %+v", ports1, ports2)
	}

	var orderPlan ServicePlan
	for _, s := range plan.Services {
		if s.Alias == "order" {
			orderPlan = s
		}
	}
	fullYAML, _, err := SynthesizeServiceConfig(root, plan, orderPlan, ports1)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeDocument(fullYAML)
	if err != nil {
		t.Fatal(err)
	}
	if got := at(doc, "server.http.host"); got != "127.0.0.1" {
		t.Fatalf("server.http.host = %v, want 127.0.0.1", got)
	}
	if got := at(doc, "server.http.port"); got != ports1.Services["order"].HTTP {
		t.Fatalf("server.http.port = %v, want %d", got, ports1.Services["order"].HTTP)
	}
	if got := at(doc, "hello.max_name_runes"); got != 128 {
		t.Fatalf("overrideFile not applied: hello.max_name_runes = %v", got)
	}
	if got := at(doc, "grpc_client.targets.user.mode"); got != "fixed" {
		t.Fatalf("grpc target mode = %v, want fixed", got)
	}
	if got := at(doc, "grpc_client.targets.user.address"); got != "127.0.0.1:13123" {
		t.Fatalf("grpc target address = %v, want 127.0.0.1:13123", got)
	}
	if got := at(doc, "config_center.type"); got != "etcd" {
		t.Fatalf("config_center.type = %v, want etcd", got)
	}
	if got := at(doc, "config_center.etcd.key"); got != "/shop-dev/config/order.yaml" {
		t.Fatalf("config_center.etcd.key = %v, want /shop-dev/config/order.yaml", got)
	}

	env, err := ParseEnvFile(filepath.Join(root, "local", "order.env"))
	if err != nil {
		t.Fatal(err)
	}
	if env["FOO"] != "bar" || env["QUOTED"] != "hello world" {
		t.Fatalf("unexpected parsed env: %v", env)
	}
}

func TestInfraMiddlewareComposeAndConfigSynthesis(t *testing.T) {
	root := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "passport", "example.com/agent/passport", []string{"full"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	passportDir := filepath.Join(root, "passport")
	for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
		writeTestFile(t, filepath.Join(passportDir, f), string(files[f].Data))
	}
	// overrideFile explicitly overrides database.password; workspace defaults must not clobber it.
	writeTestFile(t, filepath.Join(root, "local", "passport.override.yaml"), "database:\n  password: custom-secret\n")
	writeTestFile(t, filepath.Join(root, ManifestFile), "schemaVersion: 2\nname: agent\n")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra: &Infra{
			Etcd:     &EtcdInfra{Enabled: true},
			Postgres: &PostgresInfra{Enabled: true, Port: 15432, Username: "dev", Password: "devpw"},
			Redis:    &RedisInfra{Enabled: true, Port: 16379, Password: "rpw"},
			RabbitMQ: &RabbitMQInfra{Enabled: true, External: true, Host: "10.0.0.5", Port: 5672, Username: "rmq", Password: "mqpw", VHost: "/dev"},
			MinIO:    &MinIOInfra{Enabled: true, Port: 19000, UIPort: 19001},
		},
		Services: map[string]Service{
			"passport": {
				Path:         "passport",
				ConfigMode:   "etcd",
				OverrideFile: "local/passport.override.yaml",
			},
		},
	}

	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		t.Fatal(err)
	}
	if ports.Postgres != 15432 || ports.Redis != 16379 || ports.RabbitMQ != 5672 || ports.MinIO != 19000 || ports.MinIOUI != 19001 {
		t.Fatalf("unexpected allocated infra ports: %+v", ports)
	}

	// Verify compose.yaml contains local infra (etcd, postgres, redis, minio) and omits external rabbitmq.
	composePath, err := writeInfraCompose(root, m, ports)
	if err != nil {
		t.Fatal(err)
	}
	composeRaw, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatal(err)
	}
	composeStr := string(composeRaw)
	for _, want := range []string{"  etcd:\n", "  postgres:\n", "  redis:\n", "  minio:\n", `user: "0:0"`, "127.0.0.1:15432:5432", "127.0.0.1:16379:6379", "127.0.0.1:19000:9000"} {
		if !strings.Contains(composeStr, want) {
			t.Errorf("compose.yaml missing %q:\n%s", want, composeStr)
		}
	}
	if strings.Contains(composeStr, "rabbitmq:") {
		t.Errorf("external rabbitmq should not be in compose.yaml:\n%s", composeStr)
	}

	// Verify auto-DB collection.
	if dbs := collectServiceDatabases(plan.Services, "postgres"); !slices.Equal(dbs, []string{"passport"}) {
		t.Fatalf("collectServiceDatabases = %v, want [passport]", dbs)
	}

	// Verify synthesized config injects all middlewares while preserving overrideFile.
	fullYAML, _, err := SynthesizeServiceConfig(root, plan, plan.Services[0], ports)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeDocument(fullYAML)
	if err != nil {
		t.Fatal(err)
	}
	if at(doc, "database.host") != "127.0.0.1" || at(doc, "database.port") != 15432 || at(doc, "database.username") != "dev" || at(doc, "database.database") != "passport" {
		t.Fatalf("unexpected database config: %#v", at(doc, "database"))
	}
	if at(doc, "database.password") != "custom-secret" {
		t.Fatalf("overrideFile password was clobbered: %v", at(doc, "database.password"))
	}
	for _, sec := range []string{"main", "cache", "mq"} {
		if at(doc, "redis."+sec+".port") != 16379 || at(doc, "redis."+sec+".password") != "rpw" || at(doc, "redis."+sec+".key_prefix") != "passport:" {
			t.Fatalf("unexpected redis.%s config: %#v", sec, at(doc, "redis."+sec))
		}
	}
	if at(doc, "message_queue.amqp.host") != "10.0.0.5" || at(doc, "message_queue.amqp.port") != 5672 || at(doc, "message_queue.amqp.username") != "rmq" || at(doc, "message_queue.amqp.vhost") != "/dev" {
		t.Fatalf("unexpected amqp config: %#v", at(doc, "message_queue.amqp"))
	}
	// Default storage driver is local, so storage.minio should remain untouched.
	if at(doc, "storage.driver") != "local" || at(doc, "storage.minio.endpoint") != "" {
		t.Fatalf("local storage driver unexpectedly modified: %#v", at(doc, "storage"))
	}
}

func TestSynthesizeGRPCClientTargets(t *testing.T) {
	root := t.TempDir()
	writeMinimalService(t, filepath.Join(root, "passport"), "passport", "example.com/agent/passport", []string{"http", "grpc-server"})
	writeMinimalService(t, filepath.Join(root, "chat"), "chat", "example.com/agent/chat", []string{"http", "grpc-client"})
	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "agent",
		Infra:         &Infra{Etcd: &EtcdInfra{Enabled: true}},
		Services: map[string]Service{
			"passport": {Path: "passport"},
			"chat": {
				Path: "chat",
				GRPCClients: map[string]GRPCTarget{
					"peer":     {Target: "passport"},
					"static":   {Address: "127.0.0.1:19999"},
					"discover": {ServiceName: "passport.AccountService"},
				},
			},
		},
	}
	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		t.Fatal(err)
	}
	var chatPlan ServicePlan
	for _, s := range plan.Services {
		if s.Alias == "chat" {
			chatPlan = s
		}
	}
	fullYAML, _, err := SynthesizeServiceConfig(root, plan, chatPlan, ports)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeDocument(fullYAML)
	if err != nil {
		t.Fatal(err)
	}
	if at(doc, "grpc_client.targets.peer.mode") != "fixed" || at(doc, "grpc_client.targets.peer.address") == "" {
		t.Fatalf("unexpected peer target: %#v", at(doc, "grpc_client.targets.peer"))
	}
	if at(doc, "grpc_client.targets.static.mode") != "fixed" || at(doc, "grpc_client.targets.static.address") != "127.0.0.1:19999" {
		t.Fatalf("unexpected static target: %#v", at(doc, "grpc_client.targets.static"))
	}
	if at(doc, "grpc_client.targets.discover.mode") != "discovery" || at(doc, "grpc_client.targets.discover.service_name") != "passport.AccountService" {
		t.Fatalf("unexpected discover target: %#v", at(doc, "grpc_client.targets.discover"))
	}
}

func TestSharedDatabaseResolutionAndMigrationWarnings(t *testing.T) {
	root := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	mkSvc := func(name string) {
		t.Helper()
		p, err := scaffold.NewProject(pack, name, "example.com/mall/"+name, []string{"http", "database"})
		if err != nil {
			t.Fatal(err)
		}
		files, err := pack.Render(p)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, name)
		for _, f := range []string{".goairix.yaml", "go.mod", "configs/config.yaml", "main.go"} {
			writeTestFile(t, filepath.Join(dir, f), string(files[f].Data))
		}
	}
	mkSvc("order")
	mkSvc("product")
	mkSvc("audit")
	writeTestFile(t, filepath.Join(root, "local", "product.override.yaml"), "database:\n  migration:\n    enabled: false\n")

	m := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "mall",
		Infra: &Infra{
			Postgres: &PostgresInfra{Enabled: true, Database: "mall_shared"},
		},
		Services: map[string]Service{
			"order":   {Path: "order"},
			"product": {Path: "product"},
			"audit":   {Path: "audit", Database: "audit_isolated"},
		},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest validate failed: %v", err)
	}

	plan, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	byAlias := map[string]ServicePlan{}
	for _, s := range plan.Services {
		byAlias[s.Alias] = s
	}
	// Priority: service override > workspace shared DB > service config.yaml default > alias.
	if got := byAlias["order"].EffectiveDatabaseName(); got != "mall_shared" {
		t.Fatalf("order DB = %q, want mall_shared", got)
	}
	if got := byAlias["product"].EffectiveDatabaseName(); got != "mall_shared" {
		t.Fatalf("product DB = %q, want mall_shared", got)
	}
	if got := byAlias["audit"].EffectiveDatabaseName(); got != "audit_isolated" {
		t.Fatalf("audit DB = %q, want audit_isolated", got)
	}
	if dbs := collectServiceDatabases(plan.Services, "postgres"); !slices.Equal(dbs, []string{"audit_isolated", "mall_shared"}) {
		t.Fatalf("collectServiceDatabases = %v, want [audit_isolated mall_shared]", dbs)
	}

	// Both order and product share mall_shared with migrations enabled -> 1 warning.
	warnings := SharedDatabaseMigrationWarnings(root, plan.Services)
	if len(warnings) != 1 || warnings[0].Database != "mall_shared" || !slices.Equal(warnings[0].Services, []string{"order", "product"}) {
		t.Fatalf("unexpected shared DB migration warnings: %+v", warnings)
	}

	// Disabling migrations on product via overrideFile resolves the contention warning.
	m.Services["product"] = Service{Path: "product", OverrideFile: "local/product.override.yaml"}
	plan2, err := BuildPlan(root, m)
	if err != nil {
		t.Fatal(err)
	}
	if warnings2 := SharedDatabaseMigrationWarnings(root, plan2.Services); len(warnings2) != 0 {
		t.Fatalf("expected 0 warnings after disabling product migrations, got: %+v", warnings2)
	}

	// Invalid infra.postgres.database must be rejected by Validate().
	m.Infra.Postgres.Database = "bad db;drop"
	if err := m.Validate(); err == nil {
		t.Fatal("expected invalid infra.postgres.database to fail Validate")
	}
}
