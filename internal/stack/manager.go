package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/goairix/cli/internal/scaffold"
)

// Optional etcd-manager UI (disabled by default via infra.etcd.ui: false).
const managerCommit = "2ce6fe5315f1cfcf626b9a9b26ccc69114eb0007"

func managerImage(role string) string {
	return "goairix-local/etcd-manager-" + role + ":" + managerCommit[:12]
}

// resolvedManagerImage returns the Docker image for the given etcd-manager role ("backend" or "frontend")
// and reports whether it came from an explicit user-configured image (skipping local source build).
func resolvedManagerImage(m Manifest, role string) (image string, custom bool) {
	if m.Infra != nil && m.Infra.Etcd != nil && m.Infra.Etcd.UIImages != nil {
		var configured string
		switch role {
		case "backend":
			configured = strings.TrimSpace(m.Infra.Etcd.UIImages.Backend)
		case "frontend":
			configured = strings.TrimSpace(m.Infra.Etcd.UIImages.Frontend)
		}
		if configured != "" {
			return configured, true
		}
	}
	return managerImage(role), false
}

func ensureManagerImages(ctx context.Context, m Manifest, askProxy ProxyPrompt) (context.Context, error) {
	for _, role := range []string{"backend", "frontend"} {
		image, custom := resolvedManagerImage(m, role)
		if custom {
			continue
		}
		rev, err := runDocker(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.revision"}}`, image)
		if err == nil && rev == managerCommit {
			continue
		}
		ctx, err = resolveProxyContext(ctx, askProxy, "https://github.com")
		if err != nil {
			return ctx, err
		}
		args := []string{
			"buildx", "build", "--load",
			"--label", "org.opencontainers.image.revision=" + managerCommit,
			"-t", image,
			"-f", "docker/" + role + "/Dockerfile",
		}
		if proxy := scaffold.ProxyFromContext(ctx); proxy != "" {
			args = append(args,
				"--build-arg", "HTTP_PROXY="+proxy,
				"--build-arg", "HTTPS_PROXY="+proxy,
				"--build-arg", "http_proxy="+proxy,
				"--build-arg", "https_proxy="+proxy,
			)
		}
		if gp := scaffold.GoProxyFromContext(ctx); gp != "" {
			args = append(args, "--build-arg", "GOPROXY="+gp)
		}
		args = append(args, "https://github.com/goairix/etcd-manager.git#"+managerCommit)
		if _, err := runDocker(ctx, args...); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

func managerDir(root string) string {
	return filepath.Join(root, ".goairix", "etcd-manager")
}

func ensureManagerSecrets(dir string) (jwtSecret, adminPassword string, err error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	readOrCreate := func(name string, nBytes int) (string, error) {
		p := filepath.Join(dir, name)
		if b, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(b)) > 0 {
			return string(bytes.TrimSpace(b)), nil
		}
		raw := make([]byte, nBytes)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		val := hex.EncodeToString(raw)
		if err := os.WriteFile(p, []byte(val+"\n"), 0600); err != nil {
			return "", err
		}
		return val, nil
	}
	if jwtSecret, err = readOrCreate("jwt-secret", 32); err != nil {
		return "", "", err
	}
	if adminPassword, err = readOrCreate("admin-password", 12); err != nil {
		return "", "", err
	}
	return jwtSecret, adminPassword, nil
}

const managerNginxConf = `server {
    listen 80;
    root /usr/share/nginx/html;
    location / { try_files $uri $uri/ /index.html; }
    location /api/ {
        resolver 127.0.0.11 ipv6=off valid=5s;
        set $upstream http://etcd-manager-api:8080;
        proxy_pass $upstream;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
`

func addManagerComposeServices(doc *composeDoc, root string, m Manifest, ports AllocatedPorts) error {
	dir := managerDir(root)
	jwtSecret, _, err := ensureManagerSecrets(dir)
	if err != nil {
		return err
	}
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	nginxPath := filepath.Join(dir, "nginx.conf")
	if err := os.WriteFile(nginxPath, []byte(managerNginxConf), 0644); err != nil {
		return err
	}
	backendImg, _ := resolvedManagerImage(m, "backend")
	frontendImg, _ := resolvedManagerImage(m, "frontend")
	doc.Services["etcd-manager-api"] = map[string]any{
		"image":      backendImg,
		"depends_on": []string{"etcd"},
		"environment": map[string]string{
			"ETCD_ENDPOINTS": "http://etcd:2379",
			"JWT_SECRET":     jwtSecret,
		},
		"volumes": []string{dataDir + ":/app/data"},
	}
	doc.Services["etcd-manager"] = map[string]any{
		"image":      frontendImg,
		"depends_on": []string{"etcd-manager-api"},
		"ports":      []string{fmt.Sprintf("127.0.0.1:%d:80", ports.EtcdUI)},
		"volumes":    []string{nginxPath + ":/etc/nginx/conf.d/default.conf:ro"},
	}
	return nil
}

// initManagerIfNeeded waits for the etcd-manager web proxy + API to be ready, then seeds the
// workspace environment and rotates the default admin password once against 127.0.0.1:<uiPort>.
func initManagerIfNeeded(ctx context.Context, root string, m Manifest, ports AllocatedPorts) error {
	dir := managerDir(root)
	marker := filepath.Join(dir, "initialized")
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", ports.EtcdUI)
	if err := waitManagerAPIReady(ctx, baseURL, 30*time.Second); err != nil {
		return fmt.Errorf("etcd-manager did not become ready at %s: %w", baseURL, err)
	}
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	_, password, err := ensureManagerSecrets(dir)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}

	// Log in with default bootstrap password first; fall back to persisted password if already rotated.
	usedDefault := true
	token, err := managerLogin(ctx, client, baseURL, "admin123")
	if err != nil {
		usedDefault = false
		token, err = managerLogin(ctx, client, baseURL, password)
		if err != nil {
			return fmt.Errorf("login etcd-manager: %w", err)
		}
	}

	rootPrefix := m.EffectiveKeyPrefix() + "/"
	// Ignore error if environment already exists from a previous partial start.
	_, _ = managerAPI(ctx, client, http.MethodPost, baseURL+"/api/v1/environments", token, map[string]string{
		"name":           m.Name,
		"key_prefix":     rootPrefix,
		"config_prefix":  "config/",
		"gateway_prefix": "http/",
		"grpc_prefix":    "grpc/",
	})

	if usedDefault {
		if _, err := managerAPI(ctx, client, http.MethodPut, baseURL+"/api/v1/auth/password", token, map[string]string{
			"old_password": "admin123",
			"new_password": password,
		}); err != nil {
			return fmt.Errorf("update etcd-manager admin password: %w", err)
		}
	}
	return os.WriteFile(marker, []byte("ok\n"), 0600)
}

func managerLogin(ctx context.Context, client *http.Client, baseURL, password string) (string, error) {
	data, err := managerAPI(ctx, client, http.MethodPost, baseURL+"/api/v1/auth/login", "", map[string]string{
		"username": "admin",
		"password": password,
	})
	if err != nil {
		return "", err
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &login); err != nil || login.Token == "" {
		return "", errors.New("etcd-manager login did not return a token")
	}
	return login.Token, nil
}

func managerAPI(ctx context.Context, client *http.Client, method, url, token string, payload any) (json.RawMessage, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(raw)))
	}
	var envelope struct {
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope.Code == nil || *envelope.Code != 0 {
		return nil, fmt.Errorf("code=%v: %s", envelope.Code, envelope.Message)
	}
	return envelope.Data, nil
}

// waitManagerAPIReady probes /api/v1/auth/profile through the nginx web proxy.
// A healthy etcd-manager returns HTTP 401 with JSON {"code": 10002}.
func waitManagerAPIReady(ctx context.Context, baseURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	url := baseURL + "/api/v1/auth/profile"
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var envelope struct {
				Code int `json:"code"`
			}
			if resp.StatusCode == http.StatusUnauthorized && json.Unmarshal(raw, &envelope) == nil && envelope.Code == 10002 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return lastErr
}
