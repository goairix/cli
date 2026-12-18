package stack

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/mod/sumdb/dirhash"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

// archive is the official SHA-256. tree is the Go dirhash of the files in that verified archive.
// Check the tree before reusing an SDK because a stack can itself come from a Git checkout.
type goRelease struct{ archive, tree string }

var goReleases = map[string]goRelease{
	"darwin-amd64":  {"394baae971332f2bc783d6e2004ae57101479bd3b06ed8209a3fe3570d4ce498", "h1:wqxDLpDmVB+sFg1Ay5t+q1H6euopPEyQSsRVUraEyZQ="},
	"darwin-arm64":  {"e3a42e67a7a8acf450ebada2b074c7ca863000ca514907b7185b45e8f5cdff57", "h1:B0m/cgOKOHvjfJszmvDbEqkDjmk8pj7og+UzsGEiBLo="},
	"linux-amd64":   {"9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec", "h1:W+skN83Ato/UJITJdS4EhJERSUm44HcGMqL5mruFu9Q="},
	"linux-arm64":   {"6c2f29b458b5add0835f18b776f69c8881a6d88428f1484a6da55755e620757e", "h1:pvxUqFGufREXpArfck3ct6M6+eJm7Kzlhx3bhLxbltY="},
	"windows-amd64": {"71ae086f0137e665f855a811cc119152b6a783e0bbc1b906e709f46d80141eb0", "h1:jQ7TCAvuL+1WA5M5PkAofjIalut6slRkyuLpDT7RvzI="},
}

func computeTreeHash(ctx context.Context, dir string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	var files []string
	err = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("unexpected file type in Go SDK: %s", name)
		}
		files = append(files, "go/"+name)
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	return dirhash.Hash1(files, func(name string) (io.ReadCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return root.Open(strings.TrimPrefix(name, "go/"))
	})
}

func (r goRelease) verifyTree(ctx context.Context, dir string) error {
	expected := r.tree
	if expected == "" {
		if b, err := os.ReadFile(dir + ".dirhash"); err == nil {
			expected = strings.TrimSpace(string(b))
		} else {
			// Dynamic SDK directory without a recorded tree hash: fall back to verifying bin/go exists.
			if !hasGoBinary(dir) {
				return locale.Errorf("invalid Go SDK directory (missing bin/go): %s", "无效的 Go SDK 目录（缺少 bin/go）：%s", dir)
			}
			return nil
		}
	}
	sum, err := computeTreeHash(ctx, dir)
	if err != nil {
		return err
	}
	if sum != expected {
		return locale.Errorf("Go SDK checksum mismatch: %s", "Go 工具链校验失败：%s", dir)
	}
	return nil
}

// resolveGoRelease returns the pinned release metadata for minimumGo, or queries the official Go
// download index for any other version >= minimumGo to obtain its authenticated archive SHA-256.
func resolveGoRelease(ctx context.Context, goVer, platform string) (goRelease, error) {
	if goVer == minimumGo {
		if r, ok := goReleases[platform]; ok {
			return r, nil
		}
		return goRelease{}, locale.Errorf("no stack Go SDK for %s", "没有适用于 %s 的 stack Go 工具链", platform)
	}
	ext := ".tar.gz"
	if strings.HasPrefix(platform, "windows-") {
		ext = ".zip"
	}
	wantFile := goVer + "." + platform + ext
	client, err := downloadClient(ctx)
	if err != nil {
		return goRelease{}, err
	}
	indexURLs := []string{
		"https://go.dev/dl/?mode=json&include=all",
		"https://golang.google.cn/dl/?mode=json&include=all",
	}
	var errs []error
	for _, idxURL := range indexURLs {
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, idxURL, nil)
		if err != nil {
			cancel()
			errs = append(errs, err)
			continue
		}
		res, err := client.Do(req)
		if err != nil {
			cancel()
			errs = append(errs, err)
			continue
		}
		var releases []struct {
			Version string `json:"version"`
			Files   []struct {
				Filename string `json:"filename"`
				SHA256   string `json:"sha256"`
				Kind     string `json:"kind"`
			} `json:"files"`
		}
		decErr := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&releases)
		_ = res.Body.Close()
		cancel()
		if res.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Errorf("%s: %s", idxURL, res.Status))
			continue
		}
		if decErr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", idxURL, decErr))
			continue
		}
		for _, rel := range releases {
			if rel.Version != goVer {
				continue
			}
			for _, f := range rel.Files {
				if f.Filename == wantFile && f.Kind == "archive" && f.SHA256 != "" {
					return goRelease{archive: strings.ToLower(strings.TrimSpace(f.SHA256))}, nil
				}
			}
		}
		return goRelease{}, locale.Errorf("official Go release %s (%s) not found", "未找到官方 Go 版本 %s（%s）", goVer, platform)
	}
	return goRelease{}, locale.Errorf("query Go release metadata for %s: %w", "查询 Go %s 发布元数据失败：%w", goVer, errors.Join(errs...))
}

type progressContextKey struct{}

type progressConfig struct {
	out  io.Writer
	lang locale.Language
	tty  bool
}

// WithProgressOutput attaches an output writer for Go SDK download and extraction progress.
func WithProgressOutput(ctx context.Context, out io.Writer, lang locale.Language, tty bool) context.Context {
	if out == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, progressConfig{out: out, lang: lang, tty: tty})
}

func progressFromContext(ctx context.Context) (progressConfig, bool) {
	if ctx == nil {
		return progressConfig{}, false
	}
	cfg, ok := ctx.Value(progressContextKey{}).(progressConfig)
	return cfg, ok && cfg.out != nil
}

func downloadClient(ctx context.Context) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 20 * time.Second
	proxyStr, configured := scaffold.ProxySettingFromContext(ctx)
	if !configured {
		return &http.Client{Transport: tr}, nil
	}
	if proxyStr == "" {
		tr.Proxy = nil
		return &http.Client{Transport: tr}, nil
	}
	proxyURL, err := url.Parse(proxyStr)
	if err != nil {
		return nil, err
	}
	tr.Proxy = http.ProxyURL(proxyURL)
	return &http.Client{Transport: tr}, nil
}

type downloadProgress struct {
	cfg       progressConfig
	total     int64
	written   int64
	startedAt time.Time
	lastPrint time.Time
	lastPct   int
	printed   bool
}

func (p *downloadProgress) Write(b []byte) (int, error) {
	n := len(b)
	p.written += int64(n)
	if p.cfg.out == nil {
		return n, nil
	}
	now := time.Now()
	if p.cfg.tty {
		if !p.printed || now.Sub(p.lastPrint) >= 400*time.Millisecond {
			p.printLine(now, false)
		}
	} else if p.total > 0 {
		pct := int(p.written * 100 / p.total)
		if pct/25 > p.lastPct/25 && pct < 100 {
			p.lastPct = pct
			p.printLine(now, true)
		}
	}
	return n, nil
}

func (p *downloadProgress) finish() {
	if p.cfg.out == nil || p.written == 0 {
		return
	}
	p.printLine(time.Now(), true)
}

func (p *downloadProgress) printLine(now time.Time, newline bool) {
	p.lastPrint = now
	p.printed = true
	elapsed := now.Sub(p.startedAt).Seconds()
	var speedMB float64
	if elapsed > 0.05 {
		speedMB = float64(p.written) / (1024 * 1024) / elapsed
	}
	writtenMB := float64(p.written) / (1024 * 1024)
	var line string
	if p.total > 0 {
		totalMB := float64(p.total) / (1024 * 1024)
		pct := min(int(p.written*100/p.total), 100)
		line = fmt.Sprintf("  %.1f MB / %.1f MB (%d%%, %.1f MB/s)", writtenMB, totalMB, pct, speedMB)
	} else {
		line = fmt.Sprintf("  %.1f MB (%.1f MB/s)", writtenMB, speedMB)
	}
	if p.cfg.tty {
		if newline {
			_, _ = fmt.Fprintf(p.cfg.out, "\r%-48s\n", line)
		} else {
			_, _ = fmt.Fprintf(p.cfg.out, "\r%-48s", line)
		}
	} else {
		_, _ = fmt.Fprintln(p.cfg.out, line)
	}
}

// orderURLsByDirectSpeed probes candidate URLs directly in parallel (fetching up to 64KB)
// and returns them ordered with the fastest reachable URL first.
// The second return value reports whether at least one URL succeeded directly.
func orderURLsByDirectSpeed(ctx context.Context, urls []string) ([]string, bool) {
	if len(urls) == 0 {
		return nil, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	type result struct {
		url string
		ok  bool
	}
	ch := make(chan result, len(urls))
	for _, rawURL := range urls {
		go func(target string) {
			ch <- result{url: target, ok: probeDownloadSpeed(probeCtx, target)}
		}(rawURL)
	}
	var winner string
	for range urls {
		res := <-ch
		if res.ok {
			winner = res.url
			cancel()
			break
		}
	}
	if winner == "" {
		return urls, false
	}
	ordered := make([]string, 0, len(urls))
	ordered = append(ordered, winner)
	for _, u := range urls {
		if u != winner {
			ordered = append(ordered, u)
		}
	}
	return ordered, true
}

func probeDownloadSpeed(ctx context.Context, rawURL string) bool {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=0-65535")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return false
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return err == nil
}

func (r goRelease) installFromURLs(ctx context.Context, cache, name string, urls []string) (string, error) {
	dest := filepath.Join(cache, name)
	info, err := os.Lstat(dest)
	if err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("invalid Go SDK directory: %s", dest)
		}
		return dest, r.verifyTree(ctx, dest)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var errs []error
	for i, rawURL := range urls {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		hasFallback := i+1 < len(urls)
		sdk, err := r.installAttempt(ctx, cache, name, rawURL, hasFallback)
		if err == nil {
			return sdk, nil
		}
		errs = append(errs, err)
		if cfg, ok := progressFromContext(ctx); ok && hasFallback {
			_, _ = fmt.Fprintf(cfg.out, cfg.lang.Text(
				"Download from %s failed (%v), trying fallback mirror…\n",
				"从 %s 下载失败（%v），正在切换备用源…\n",
			), urlHost(rawURL), err)
		}
	}
	return "", errors.Join(errs...)
}

func urlHost(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

func (r goRelease) install(ctx context.Context, cache, name, rawURL string) (string, error) {
	return r.installAttempt(ctx, cache, name, rawURL, false)
}

type byteCounter struct {
	n atomic.Int64
}

func (c *byteCounter) Write(b []byte) (int, error) {
	c.n.Add(int64(len(b)))
	return len(b), nil
}

func (r goRelease) installAttempt(ctx context.Context, cache, name, rawURL string, abortIfSlow bool) (string, error) {
	dest := filepath.Join(cache, name)
	info, err := os.Lstat(dest)
	if err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("invalid Go SDK directory: %s", dest)
		}
		return dest, r.verifyTree(ctx, dest)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	stage, err := os.MkdirTemp(cache, ".install-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	dlCtx, cancelCause := context.WithCancelCause(ctx)
	dlCtx, cancelTimeout := context.WithTimeout(dlCtx, 10*time.Minute)
	defer cancelTimeout()
	defer cancelCause(nil)
	client, err := downloadClient(dlCtx)
	if err != nil {
		return "", err
	}
	if cfg, ok := progressFromContext(dlCtx); ok {
		_, _ = fmt.Fprintf(cfg.out, cfg.lang.Text(
			"Downloading %s from %s…\n",
			"正在从 %s 下载 %s…\n",
		), cfg.lang.Text(name, urlHost(rawURL)), cfg.lang.Text(urlHost(rawURL), name))
	}
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", rawURL, res.Status)
	}
	archive := filepath.Join(stage, "sdk.archive")
	file, err := os.Create(archive)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	counter := &byteCounter{}
	writers := []io.Writer{file, hash, counter}
	var prog *downloadProgress
	if cfg, ok := progressFromContext(dlCtx); ok {
		prog = &downloadProgress{cfg: cfg, total: res.ContentLength, startedAt: time.Now()}
		writers = append(writers, prog)
	}
	stopWatch := make(chan struct{})
	if abortIfSlow {
		started := time.Now()
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopWatch:
					return
				case <-dlCtx.Done():
					return
				case now := <-ticker.C:
					elapsed := now.Sub(started).Seconds()
					if elapsed >= 6 {
						rate := float64(counter.n.Load()) / elapsed
						if rate < 128*1024 {
							cancelCause(errors.New("download speed too slow (<128 KB/s)"))
							return
						}
					}
				}
			}
		}()
	}
	_, copyErr := io.Copy(io.MultiWriter(writers...), io.LimitReader(res.Body, 256<<20))
	close(stopWatch)
	if prog != nil {
		prog.finish()
	}
	if copyErr != nil && errors.Is(copyErr, context.Canceled) && ctx.Err() == nil {
		if cause := context.Cause(dlCtx); cause != nil {
			copyErr = cause
		}
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != r.archive {
		return "", locale.Errorf("download checksum mismatch: %s", "下载文件校验失败：%s", rawURL)
	}
	if cfg, ok := progressFromContext(dlCtx); ok {
		_, _ = fmt.Fprintf(cfg.out, cfg.lang.Text(
			"Verifying and extracting %s…\n",
			"正在校验并解压 %s…\n",
		), name)
	}
	if strings.HasSuffix(rawURL, ".zip") {
		z, err := zip.OpenReader(archive)
		if err != nil {
			return "", err
		}
		if err := errors.Join(os.CopyFS(stage, z), z.Close()); err != nil {
			return "", fmt.Errorf("extract %s: %w", name, err)
		}
	} else {
		if err := extractTarGz(archive, stage); err != nil {
			return "", fmt.Errorf("extract %s: %w", name, err)
		}
	}
	sdk := filepath.Join(stage, "go")
	var treeSum string
	if r.tree != "" {
		if err := r.verifyTree(dlCtx, sdk); err != nil {
			return "", err
		}
	} else {
		if sum, err := computeTreeHash(dlCtx, sdk); err == nil {
			treeSum = sum
		}
	}
	if err := os.Rename(sdk, dest); err != nil {
		return "", err
	}
	if treeSum != "" {
		_ = os.WriteFile(dest+".dirhash", []byte(treeSum+"\n"), 0600)
	}
	return dest, nil
}

// extractTarGz extracts a .tar.gz archive purely in Go using os.Root confinement so it works
// identically on macOS, Linux, and Windows (avoiding GNU tar vs bsdtar drive-letter conflicts).
func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || clean == "" {
			continue
		}
		if !fs.ValidPath(clean) {
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		rel := filepath.FromSlash(clean)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(rel, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if dir := filepath.Dir(rel); dir != "." {
				if err := root.MkdirAll(dir, 0755); err != nil {
					return err
				}
			}
			mode := fs.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0644
			}
			out, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, io.LimitReader(tr, 256<<20))
			chmodErr := out.Chmod(mode)
			closeErr := out.Close()
			if err := errors.Join(copyErr, chmodErr, closeErr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if dir := filepath.Dir(rel); dir != "." {
				if err := root.MkdirAll(dir, 0755); err != nil {
					return err
				}
			}
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("unsafe symlink %q -> %q", hdr.Name, hdr.Linkname)
			}
			resolved := path.Clean(path.Join(path.Dir(clean), filepath.ToSlash(hdr.Linkname)))
			if !fs.ValidPath(resolved) {
				return fmt.Errorf("symlink escapes root: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if err := root.Symlink(hdr.Linkname, rel); err != nil {
				return err
			}
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		default:
			return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
	}
}
