package scaffold

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	releaseBase       = "https://github.com/goairix/cli/releases/download/"
	releaseBaseEnvVar = "GOAIRIX_TEMPLATE_BASE_URL"
	releaseAsset      = "goairix-templates.zip"
)

// The v0.3.0 release has no template asset. Preserve the published project lock offline.
const legacy030Digest = "2b650b9c2f8c5fbacbe32f497da662fc4e9acae3ed23a34ccdcfc8bebb623081"

//go:embed compat/templates-v0.3.0.zip
var legacy030Archive []byte

func resolveReleaseBase() (string, *url.URL, error) {
	raw := strings.TrimSpace(os.Getenv(releaseBaseEnvVar))
	if raw == "" {
		raw = releaseBase
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", nil, fmt.Errorf("invalid %s %q", releaseBaseEnvVar, raw)
	}
	host := strings.ToLower(u.Hostname())
	localHTTP := u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")
	if u.Scheme != "https" && !localHTTP {
		return "", nil, fmt.Errorf("%s must use https (or localhost http), got %q", releaseBaseEnvVar, raw)
	}
	if !strings.HasSuffix(raw, "/") {
		raw += "/"
	}
	return raw, u, nil
}

func newReleaseClient(ctx context.Context, base *url.URL) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxyStr, configured := ProxySettingFromContext(ctx); configured {
		if proxyStr == "" {
			tr.Proxy = nil
		} else {
			proxyURL, err := url.Parse(proxyStr)
			if err != nil {
				return nil, fmt.Errorf("invalid proxy URL: %w", err)
			}
			tr.Proxy = http.ProxyURL(proxyURL)
		}
	}
	allowedHost := strings.ToLower(base.Hostname())
	allowedScheme := base.Scheme
	allowedPort := base.Port()
	return &http.Client{
		Timeout:   2 * time.Minute,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.User != nil {
				return fmt.Errorf("invalid template release redirect")
			}
			host := strings.ToLower(req.URL.Hostname())
			if allowedHost == "github.com" && req.URL.Scheme == "https" && req.URL.Port() == "" {
				switch host {
				case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
					return nil
				}
			}
			if req.URL.Scheme == allowedScheme && host == allowedHost && req.URL.Port() == allowedPort {
				return nil
			}
			return fmt.Errorf("invalid template release redirect")
		},
	}, nil
}

func validateLock(lock TemplateLock) error {
	if !exactTag(lock.Version) {
		return fmt.Errorf("template.version must be an exact release tag, got %q", lock.Version)
	}
	if !isHex(lock.SHA256, 64) {
		return fmt.Errorf("template.sha256 must be a full lowercase SHA-256 digest")
	}
	if !isHex(lock.AppCommit, 40) {
		return fmt.Errorf("template.app_commit must be a full lowercase commit hash")
	}
	return nil
}

// ResolvePack obtains the precise historical artifact in the project record.
func ResolvePack(ctx context.Context, lock TemplateLock) (*Pack, error) {
	if err := validateLock(lock); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := EmbeddedPack()
	if err != nil {
		return nil, err
	}
	if p.Lock.SHA256 == lock.SHA256 {
		if p.Lock != lock {
			return nil, fmt.Errorf("template %s: embedded archive metadata disagrees with project lock", lock.Version)
		}
		return p, nil
	}
	if lock.SHA256 == legacy030Digest {
		return readPack(legacy030Archive, lock)
	}
	baseStr, baseURL, err := resolveReleaseBase()
	if err != nil {
		return nil, err
	}
	client, err := newReleaseClient(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	p, err = resolveCachedPackFromBase(ctx, client, baseStr, filepath.Join(root, "goairix", "templates"), lock)
	if err != nil {
		return nil, fmt.Errorf("template %s: %w", lock.Version, err)
	}
	return p, nil
}

// A process only downloads one historical pack at a time. Multiple CLI processes
// publish identical verified bytes with a no-replace hard link.
var resolveSlot = make(chan struct{}, 1)

func readCachedPack(name string, lock TemplateLock) (*Pack, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > archiveLimit {
		return nil, fmt.Errorf("invalid cache file type or size")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := boundedRead(f, archiveLimit)
	if err != nil {
		return nil, err
	}
	return readPack(data, lock)
}

func resolveCachedPack(ctx context.Context, client *http.Client, cache string, lock TemplateLock) (*Pack, error) {
	return resolveCachedPackFromBase(ctx, client, releaseBase, cache, lock)
}

func resolveCachedPackFromBase(ctx context.Context, client *http.Client, baseURL, cache string, lock TemplateLock) (*Pack, error) {
	select {
	case resolveSlot <- struct{}{}:
		defer func() { <-resolveSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dest := filepath.Join(cache, lock.SHA256+".zip")
	p, err := readCachedPack(dest, lock)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove invalid template cache %s and retry: %w", dest, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+lock.Version+"/"+releaseAsset, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download release asset: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download release asset: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > archiveLimit {
		return nil, fmt.Errorf("template download exceeds size limit")
	}
	if err = os.MkdirAll(cache, 0700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(cache, ".download-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, archiveLimit+1))
	closeErr := tmp.Close()
	if err != nil {
		return nil, fmt.Errorf("download release asset: %w", err)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if n > archiveLimit {
		return nil, fmt.Errorf("template download exceeds size limit")
	}
	p, err = readCachedPack(tmp.Name(), lock)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = os.Link(tmp.Name(), dest); errors.Is(err, os.ErrExist) {
		return readCachedPack(dest, lock)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}
