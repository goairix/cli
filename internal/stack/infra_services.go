package stack

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
)

const (
	defaultPostgresImage = "postgres:17-alpine"
	defaultMySQLImage    = "mysql:8.4"
	defaultRedisImage    = "redis:7-alpine"
	defaultRabbitMQImage = "rabbitmq:4-management-alpine"
	defaultMinIOImage    = "satantime/minio-server:RELEASE.2024-03-21T23-13-43Z"
)

func addLocalMiddlewareComposeServices(doc *composeDoc, m Manifest, ports AllocatedPorts) {
	proj := composeProjectName(m)

	if m.PostgresLocal() {
		p := m.Infra.Postgres
		vol := proj + "-postgres-data"
		doc.Services["postgres"] = map[string]any{
			"image": p.EffectiveImage(),
			"environment": map[string]string{
				"POSTGRES_USER":     p.EffectiveUsername(),
				"POSTGRES_PASSWORD": p.EffectivePassword(),
				"POSTGRES_DB":       "postgres",
			},
			"ports":   []string{fmt.Sprintf("127.0.0.1:%d:5432", ports.Postgres)},
			"volumes": []string{vol + ":/var/lib/postgresql/data"},
		}
		doc.Volumes[vol] = map[string]any{}
	}

	if m.MySQLLocal() {
		my := m.Infra.MySQL
		vol := proj + "-mysql-data"
		env := map[string]string{
			"MYSQL_ROOT_PASSWORD": my.EffectivePassword(),
		}
		if u := my.EffectiveUsername(); u != "root" {
			env["MYSQL_USER"] = u
			env["MYSQL_PASSWORD"] = my.EffectivePassword()
		}
		doc.Services["mysql"] = map[string]any{
			"image":       my.EffectiveImage(),
			"environment": env,
			"ports":       []string{fmt.Sprintf("127.0.0.1:%d:3306", ports.MySQL)},
			"volumes":     []string{vol + ":/var/lib/mysql"},
		}
		doc.Volumes[vol] = map[string]any{}
	}

	if m.RedisLocal() {
		r := m.Infra.Redis
		vol := proj + "-redis-data"
		cmd := []string{"redis-server", "--appendonly", "yes"}
		if r.Password != "" {
			cmd = append(cmd, "--requirepass", r.Password)
		}
		doc.Services["redis"] = map[string]any{
			"image":   r.EffectiveImage(),
			"command": cmd,
			"ports":   []string{fmt.Sprintf("127.0.0.1:%d:6379", ports.Redis)},
			"volumes": []string{vol + ":/data"},
		}
		doc.Volumes[vol] = map[string]any{}
	}

	if m.RabbitMQLocal() {
		mq := m.Infra.RabbitMQ
		vol := proj + "-rabbitmq-data"
		doc.Services["rabbitmq"] = map[string]any{
			"image": mq.EffectiveImage(),
			"environment": map[string]string{
				"RABBITMQ_DEFAULT_USER":  mq.EffectiveUsername(),
				"RABBITMQ_DEFAULT_PASS":  mq.EffectivePassword(),
				"RABBITMQ_DEFAULT_VHOST": mq.EffectiveVHost(),
			},
			"ports": []string{
				fmt.Sprintf("127.0.0.1:%d:5672", ports.RabbitMQ),
				fmt.Sprintf("127.0.0.1:%d:15672", ports.RabbitMQUI),
			},
			"volumes": []string{vol + ":/var/lib/rabbitmq"},
		}
		doc.Volumes[vol] = map[string]any{}
	}

	if m.MinIOLocal() {
		mi := m.Infra.MinIO
		vol := proj + "-minio-data"
		doc.Services["minio"] = map[string]any{
			"image":   mi.EffectiveImage(),
			"user":    "0:0", // Ensure named volume /data is writable across both minio/minio and non-root alpine/minio images.
			"command": []string{"server", "/data", "--console-address", ":9001"},
			"environment": map[string]string{
				"MINIO_ROOT_USER":     mi.EffectiveAccessKey(),
				"MINIO_ROOT_PASSWORD": mi.EffectiveSecretKey(),
			},
			"ports": []string{
				fmt.Sprintf("127.0.0.1:%d:9000", ports.MinIO),
				fmt.Sprintf("127.0.0.1:%d:9001", ports.MinIOUI),
			},
			"volumes": []string{vol + ":/data"},
		}
		doc.Volumes[vol] = map[string]any{}
	}
}

func waitLocalMiddlewaresReady(ctx context.Context, composePath string, m Manifest, services []ServicePlan, ports AllocatedPorts, lang locale.Language, out io.Writer) error {
	if m.PostgresLocal() {
		user := m.Infra.Postgres.EffectiveUsername()
		if err := waitDockerExecReady(ctx, 45*time.Second, composePath, "postgres", "pg_isready", "-U", user); err != nil {
			return fmt.Errorf("postgres did not become ready on 127.0.0.1:%d: %w", ports.Postgres, err)
		}
		if dbs := collectServiceDatabases(services, "postgres"); len(dbs) > 0 {
			if err := ensurePostgresDatabases(ctx, composePath, user, dbs); err != nil {
				return err
			}
		}
		writeProgress(out, lang, "Local postgres ready on 127.0.0.1:%d\n", "本地 PostgreSQL 已就绪：127.0.0.1:%d\n", ports.Postgres)
	}

	if m.MySQLLocal() {
		pw := m.Infra.MySQL.EffectivePassword()
		if err := waitDockerExecReadyEnv(ctx, 60*time.Second, composePath, []string{"MYSQL_PWD=" + pw}, "mysql", "mysqladmin", "ping", "-h", "127.0.0.1", "-u", "root"); err != nil {
			return fmt.Errorf("mysql did not become ready on 127.0.0.1:%d: %w", ports.MySQL, err)
		}
		if dbs := collectServiceDatabases(services, "mysql"); len(dbs) > 0 {
			if err := ensureMySQLDatabases(ctx, composePath, m.Infra.MySQL.EffectiveUsername(), pw, dbs); err != nil {
				return err
			}
		}
		writeProgress(out, lang, "Local mysql ready on 127.0.0.1:%d\n", "本地 MySQL 已就绪：127.0.0.1:%d\n", ports.MySQL)
	}

	if m.RedisLocal() {
		args := []string{"redis-cli"}
		if pw := m.Infra.Redis.Password; pw != "" {
			args = append(args, "-a", pw, "--no-auth-warning")
		}
		args = append(args, "ping")
		if err := waitDockerExecReady(ctx, 20*time.Second, composePath, "redis", args...); err != nil {
			return fmt.Errorf("redis did not become ready on 127.0.0.1:%d: %w", ports.Redis, err)
		}
		writeProgress(out, lang, "Local redis ready on 127.0.0.1:%d\n", "本地 Redis 已就绪：127.0.0.1:%d\n", ports.Redis)
	}

	if m.RabbitMQLocal() {
		if err := waitDockerExecReady(ctx, 45*time.Second, composePath, "rabbitmq", "rabbitmq-diagnostics", "-q", "ping"); err != nil {
			return fmt.Errorf("rabbitmq did not become ready on 127.0.0.1:%d: %w", ports.RabbitMQ, err)
		}
		writeProgress(out, lang, "Local rabbitmq ready on 127.0.0.1:%d (UI: http://127.0.0.1:%d)\n", "本地 RabbitMQ 已就绪：127.0.0.1:%d（管理页面：http://127.0.0.1:%d）\n", ports.RabbitMQ, ports.RabbitMQUI)
	}

	if m.MinIOLocal() {
		if err := waitHTTPStatusReady(ctx, fmt.Sprintf("http://127.0.0.1:%d/minio/health/live", ports.MinIO), 30*time.Second); err != nil {
			return fmt.Errorf("minio did not become ready on 127.0.0.1:%d: %w", ports.MinIO, err)
		}
		writeProgress(out, lang, "Local minio ready on http://127.0.0.1:%d (Console: http://127.0.0.1:%d)\n", "本地 MinIO 已就绪：http://127.0.0.1:%d（控制台：http://127.0.0.1:%d）\n", ports.MinIO, ports.MinIOUI)
	}

	return nil
}

func waitDockerExecReady(ctx context.Context, timeout time.Duration, composePath, service string, cmdArgs ...string) error {
	return waitDockerExecReadyEnv(ctx, timeout, composePath, nil, service, cmdArgs...)
}

func waitDockerExecReadyEnv(ctx context.Context, timeout time.Duration, composePath string, envVars []string, service string, cmdArgs ...string) error {
	deadline := time.Now().Add(timeout)
	args := []string{"compose", "-f", composePath, "exec", "-T"}
	for _, kv := range envVars {
		args = append(args, "-e", kv)
	}
	args = append(args, service)
	args = append(args, cmdArgs...)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := runDocker(ctx, args...); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return lastErr
}

func waitHTTPStatusReady(ctx context.Context, targetURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return lastErr
}

func collectServiceDatabases(services []ServicePlan, driver string) []string {
	var dbs []string
	for _, s := range services {
		if !s.HasComponent("database") {
			continue
		}
		if s.EffectiveDatabaseDriver() != driver {
			continue
		}
		db := s.EffectiveDatabaseName()
		if db != "" && validDatabaseName(db) && !slices.Contains(dbs, db) {
			dbs = append(dbs, db)
		}
	}
	slices.Sort(dbs)
	return dbs
}

func ensurePostgresDatabases(ctx context.Context, composePath, user string, dbs []string) error {
	for _, db := range dbs {
		query := fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s'", db)
		out, err := runDocker(ctx, "compose", "-f", composePath, "exec", "-T", "postgres",
			"psql", "-U", user, "-d", "postgres", "-tAc", query)
		if err != nil {
			return fmt.Errorf("check postgres database %q: %w", db, err)
		}
		if strings.TrimSpace(out) == "1" {
			continue
		}
		createSQL := fmt.Sprintf(`CREATE DATABASE "%s"`, db)
		if _, err := runDocker(ctx, "compose", "-f", composePath, "exec", "-T", "postgres",
			"psql", "-U", user, "-d", "postgres", "-c", createSQL); err != nil {
			return fmt.Errorf("create postgres database %q: %w", db, err)
		}
	}
	return nil
}

func ensureMySQLDatabases(ctx context.Context, composePath, user, password string, dbs []string) error {
	for _, db := range dbs {
		stmt := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", db)
		if user != "" && user != "root" {
			stmt += fmt.Sprintf(" GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'; FLUSH PRIVILEGES;", db, user)
		}
		if _, err := runDocker(ctx, "compose", "-f", composePath, "exec", "-T", "-e", "MYSQL_PWD="+password, "mysql",
			"mysql", "-h", "127.0.0.1", "-u", "root", "-e", stmt); err != nil {
			return fmt.Errorf("create mysql database %q: %w", db, err)
		}
	}
	return nil
}
