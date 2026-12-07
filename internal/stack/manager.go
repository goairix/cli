package stack

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Peeled commit of the upstream v0.1.0 release.
const managerCommit = "2ce6fe5315f1cfcf626b9a9b26ccc69114eb0007"

func managerImage(role string) string {
	return "goairix-local/etcd-manager-" + role + ":" + managerCommit[:12]
}

func buildManagerImages(ctx context.Context) error {
	for _, role := range []string{"backend", "frontend"} {
		image := managerImage(role)
		rev, err := docker(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.revision"}}`, image)
		if err == nil && rev == managerCommit {
			continue
		}
		if _, err := docker(ctx, "buildx", "build", "--load", "--label", "org.opencontainers.image.revision="+managerCommit, "-t", image,
			"-f", "docker/"+role+"/Dockerfile", "https://github.com/goairix/etcd-manager.git#"+managerCommit); err != nil {
			return err
		}
	}
	return nil
}

func managerEnvironments(m Manifest, alias string) []map[string]string {
	prefixes := map[string]string{}
	if c := m.ConfigCenter; c != nil && c.Backend == alias {
		prefixes["config_prefix"] = strings.TrimRight(c.KeyPrefix, "/") + "/"
	}
	if r := m.Registry; r != nil {
		if b := r.HTTP; b != nil && b.Backend == alias {
			prefixes["gateway_prefix"] = effectivePrefix("http", b.Prefix)
		}
		if b := r.GRPC; b != nil && b.Backend == alias {
			prefixes["grpc_prefix"] = effectivePrefix("grpc", b.Prefix)
		}
	}
	// Absolute keys can share one environment. Relative keys can share one
	// when their first directory matches. v0.1.0 requires a nonempty root.
	groups := map[string]map[string]string{}
	for field, prefix := range prefixes {
		first, _, _ := strings.Cut(prefix, "/")
		root := first + "/"
		if prefix == root && first != "" {
			if field == "gateway_prefix" {
				// The upstream registry page always inserts a slash between the
				// root and directory. A top-level relative namespace is KV-only.
				continue
			}
			root = first
		}
		if groups[root] == nil {
			groups[root] = map[string]string{}
		}
		groups[root][field] = prefix
	}
	var environments []map[string]string
	for i, base := range keys(groups) {
		fields := groups[base]
		root := base
		// Prefer the actual common directory (e.g. /shop/dev/) for display.
		for i, k := range keys(fields) {
			key := strings.TrimSuffix(fields[k], "/")
			parent := key[:strings.LastIndex(key, "/")+1]
			if i == 0 && len(parent) > len(root) {
				root = parent
			}
			for len(root) > len(base) && !strings.HasPrefix(parent, root) {
				v := strings.TrimSuffix(root, "/")
				root = v[:strings.LastIndex(v, "/")+1]
			}
		}
		name := m.Name
		if i > 0 {
			name = fmt.Sprintf("%s-%d", m.Name, i+1)
		}
		env := map[string]string{"name": name, "key_prefix": root}
		for field, prefix := range fields {
			env[field] = strings.TrimPrefix(prefix, root)
		}
		environments = append(environments, env)
	}
	return environments
}

// The bootstrap server has no network interfaces except loopback. Credentials travel
// over stdin to its local HTTP API and never appear in Docker arguments or logs.
func managerRequest(ctx context.Context, builder, id, method, path, token string, payload map[string]string) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	// curl reads both credentials and the request body from stdin.
	input := fmt.Sprintf("header = %q\ndata-binary = %q\n", "Authorization: Bearer "+token, string(body))
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--network", "container:"+id, builder,
		"curl", "--silent", "--show-error", "--fail", "--max-time", "5", "--request", method,
		"--header", "Content-Type: application/json", "--config", "-", "http://127.0.0.1:8080/api/v1/"+path)
	cmd.Stdin = strings.NewReader(input)
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("manager %s: %w", path, err)
	}
	var result struct {
		Message string
		Code    *int
		Data    json.RawMessage
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.Code == nil || *result.Code != 0 {
		return nil, fmt.Errorf("manager %s: %s", path, result.Message)
	}
	return result.Data, nil
}

func seedManager(ctx context.Context, builder, db, password string, environments []map[string]string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	id, err := docker(ctx, "run", "--rm", "-d", "--network", "none", "--log-driver", "none", "-v", db+":/app/data",
		"--entrypoint", "timeout", managerImage("backend"), "90", "./etcd-manager")
	if err != nil {
		return err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		_, closeErr := docker(cleanup, "stop", "--time", "5", id)
		err = errors.Join(err, closeErr)
	}()
	var result struct{ Token string }
	for {
		raw, e := managerRequest(ctx, builder, id, http.MethodPost, "auth/login", "", map[string]string{"username": "admin", "password": "admin123"})
		if e == nil {
			if e = json.Unmarshal(raw, &result); e != nil || result.Token == "" {
				return errors.New("invalid etcd-manager login response")
			}
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("etcd-manager bootstrap login: %w", errors.Join(ctx.Err(), e))
		case <-time.After(250 * time.Millisecond):
		}
	}
	for _, env := range environments {
		if _, err = managerRequest(ctx, builder, id, http.MethodPost, "environments", result.Token, env); err != nil {
			return err
		}
	}
	_, err = managerRequest(ctx, builder, id, http.MethodPut, "auth/password", result.Token, map[string]string{"old_password": "admin123", "new_password": password})
	return err
}

// Publish the initialized SQLite database and its credentials together. A failed
// first start can be retried without touching an existing manager or etcd member.
func initializeManager(ctx context.Context, dir, builder string, m Manifest, cluster *clusterRecord) error {
	alias := cluster.Alias
	path := filepath.Join(dir, "manager-"+alias)
	environments := managerEnvironments(m, alias)
	input := objectDigest(environments)
	var previous string
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return fmt.Errorf("expected private manager directory %s", path)
		}
		db, err := os.Lstat(filepath.Join(path, "db"))
		if err != nil {
			return err
		}
		if !db.IsDir() {
			return fmt.Errorf("invalid manager database directory %s", path)
		}
		for _, name := range []string{"db/data.db", "jwt.env"} {
			f, err := os.Lstat(filepath.Join(path, name))
			if err != nil {
				return err
			}
			if !f.Mode().IsRegular() || f.Size() == 0 {
				return fmt.Errorf("invalid existing manager file %s", name)
			}
		}
		if cluster.ManagerInitialized {
			return nil
		}
		recorded, err := os.ReadFile(filepath.Join(path, "seed-input"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if string(recorded) == input {
			return nil
		}
		// An interrupted deployment can predate seed-input. Keep its private
		// database and credentials together when preparing a different seed.
		previous = path + ".unconfirmed-" + rand.Text()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if cluster.ManagerInitialized {
		return fmt.Errorf("manager state is missing; restore %s", path)
	}
	tmp, err := os.MkdirTemp(dir, ".manager-init-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	db := filepath.Join(tmp, "db")
	if err = os.Mkdir(db, 0700); err != nil {
		return err
	}
	pw := rand.Text()
	if err = saveFile(filepath.Join(tmp, "admin-password"), []byte(pw+"\n")); err != nil {
		return err
	}
	if err = saveFile(filepath.Join(tmp, "jwt.env"), []byte("JWT_SECRET="+rand.Text()+"\n")); err != nil {
		return err
	}
	if err = saveFile(filepath.Join(tmp, "seed-input"), []byte(input)); err != nil {
		return err
	}
	if err = seedManager(ctx, builder, db, pw, environments); err != nil {
		return err
	}
	if previous != "" {
		if err = os.Rename(path, previous); err != nil {
			return err
		}
		if err = os.Rename(tmp, path); err != nil {
			return errors.Join(err, os.Rename(previous, path))
		}
		return nil
	}
	return os.Rename(tmp, path)
}

func (r *runtimeState) addManager(doc *composeFile, m Manifest, alias string) error {
	name := "manager-" + alias
	path := filepath.Join(r.dir, name)
	doc.Services[name+"-api"] = map[string]any{
		"image":       managerImage("backend"),
		"environment": map[string]string{"ETCD_ENDPOINTS": strings.Join(backendURLs(m, alias), ",")},
		"env_file":    []any{map[string]any{"path": filepath.Join(path, "jwt.env"), "format": "raw"}},
		"volumes":     []any{map[string]any{"type": "bind", "source": filepath.Join(path, "db"), "target": "/app/data", "bind": map[string]any{"create_host_path": false}}},
	}
	conf := `server {
    listen 80;
    root /usr/share/nginx/html;
    location / { try_files $uri $uri/ /index.html; }
    location /api/ {
        resolver 127.0.0.11 ipv6=off valid=5s;
        set $upstream http://` + name + `-api:8080;
        proxy_pass $upstream;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
`
	file, err := immutableConfig(r.dir, name+"-nginx", []byte(conf))
	if err != nil {
		return err
	}
	doc.Services[name+"-web"] = map[string]any{
		"image":   managerImage("frontend"),
		"ports":   []any{map[string]any{"host_ip": "127.0.0.1", "target": 80}},
		"volumes": []string{file + ":/etc/nginx/conf.d/default.conf:ro"},
	}
	return nil
}

// Probe the protected API through the same nginx listener the browser uses.
// The expected anonymous response is independent of the user's current password.
func waitManagerReady(ctx context.Context, builder, api, web string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last error
	for {
		for _, id := range []string{api, web} {
			container, err := inspectResource(ctx, "container", id)
			if err != nil {
				return err
			}
			if container.State != "running" {
				return fmt.Errorf("manager container %s is %q", id, container.State)
			}
		}
		raw, err := docker(ctx, "run", "--rm", "--network", "container:"+web, builder,
			"curl", "--silent", "--show-error", "--max-time", "3", "--write-out", "\n%{http_code}", "http://127.0.0.1/api/v1/auth/profile")
		body, unauthorized := strings.CutSuffix(raw, "\n401")
		var response struct{ Code int }
		if err == nil && unauthorized && json.Unmarshal([]byte(body), &response) == nil && response.Code == 10002 {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("manager web proxy did not return the API authentication response: %w", errors.Join(ctx.Err(), last))
		case <-time.After(250 * time.Millisecond):
		}
	}
}
