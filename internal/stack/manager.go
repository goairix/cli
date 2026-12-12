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

func ensureManagerImages(ctx context.Context, m Manifest) error {
	for _, role := range []string{"backend", "frontend"} {
		image, custom := resolvedManagerImage(m, role)
		if custom {
			continue
		}
		rev, err := runDocker(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.revision"}}`, image)
		if err == nil && rev == managerCommit {
			continue
		}
		if _, err := runDocker(ctx, "buildx", "build", "--load",
			"--label", "org.opencontainers.image.revision="+managerCommit,
			"-t", image,
			"-f", "docker/"+role+"/Dockerfile",
			"https://github.com/goairix/etcd-manager.git#"+managerCommit); err != nil {
			return err
		}
	}
	return nil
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
	backendImg, _ := resolvedManagerImage(m, "backend")
	frontendImg, _ := resolvedManagerImage(m, "frontend")
	doc.Services["etcd-manager-api"] = map[string]any{
		"image":      backendImg,
		"depends_on": []string{"etcd"},
		"environment": map[string]string{
			"SERVER_PORT": "8080",
			"DB_PATH":     "/app/data/etcd-manager.db",
			"JWT_SECRET":  jwtSecret,
		},
		"volumes": []string{dataDir + ":/app/data"},
	}
	doc.Services["etcd-manager"] = map[string]any{
		"image":      frontendImg,
		"depends_on": []string{"etcd-manager-api"},
		"ports":      []string{fmt.Sprintf("127.0.0.1:%d:80", ports.EtcdUI)},
		"environment": map[string]string{
			"BACKEND_HOST": "etcd-manager-api",
			"BACKEND_PORT": "8080",
		},
	}
	return nil
}

// initManagerIfNeeded initializes the optional etcd-manager admin account, local etcd cluster,
// and single workspace environment once against 127.0.0.1:<uiPort>.
func initManagerIfNeeded(ctx context.Context, root string, m Manifest, ports AllocatedPorts) error {
	dir := managerDir(root)
	marker := filepath.Join(dir, "initialized")
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	_, password, err := ensureManagerSecrets(dir)
	if err != nil {
		return err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", ports.EtcdUI)
	if err := waitHTTPReady(ctx, baseURL+"/api/v1/auth/status", 30*time.Second); err != nil {
		return fmt.Errorf("etcd-manager did not become ready at %s: %w", baseURL, err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	var status struct {
		Initialized bool `json:"initialized"`
	}
	if body, err := managerAPI(ctx, client, http.MethodGet, baseURL+"/api/v1/auth/status", "", nil); err == nil {
		_ = json.Unmarshal(body, &status)
	}
	if !status.Initialized {
		if _, err := managerAPI(ctx, client, http.MethodPost, baseURL+"/api/v1/auth/setup", "", map[string]any{
			"username": "admin",
			"password": password,
		}); err != nil {
			return fmt.Errorf("initialize etcd-manager admin: %w", err)
		}
	}
	loginRaw, err := managerAPI(ctx, client, http.MethodPost, baseURL+"/api/v1/auth/login", "", map[string]any{
		"username": "admin",
		"password": password,
	})
	if err != nil {
		return fmt.Errorf("login etcd-manager: %w", err)
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginRaw, &login); err != nil || login.Token == "" {
		return errors.New("etcd-manager login did not return a token")
	}
	clusterRaw, err := managerAPI(ctx, client, http.MethodPost, baseURL+"/api/v1/clusters", login.Token, map[string]any{
		"name":      m.Name,
		"endpoints": "http://etcd:2379",
	})
	if err != nil {
		return fmt.Errorf("register local etcd in etcd-manager: %w", err)
	}
	var cluster struct {
		ID any `json:"id"`
	}
	_ = json.Unmarshal(clusterRaw, &cluster)
	if cluster.ID != nil {
		rootPrefix := m.EffectiveKeyPrefix() + "/"
		_, _ = managerAPI(ctx, client, http.MethodPost, fmt.Sprintf("%s/api/v1/clusters/%v/environments", baseURL, cluster.ID), login.Token, map[string]any{
			"name":           m.Name,
			"prefix":         rootPrefix,
			"config_prefix":  rootPrefix + "config/",
			"gateway_prefix": m.HTTPRegistryPrefix(),
			"grpc_prefix":    m.GRPCRegistryPrefix(),
		})
	}
	return os.WriteFile(marker, []byte("ok\n"), 0600)
}

func managerAPI(ctx context.Context, client *http.Client, method, url, token string, payload any) ([]byte, error) {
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
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bytes.TrimSpace(data)))
	}
	return data, nil
}

func waitHTTPReady(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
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
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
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
