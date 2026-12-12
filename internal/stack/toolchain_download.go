package stack

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func (r goRelease) verifyTree(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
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
		return err
	}
	sum, err := dirhash.Hash1(files, func(name string) (io.ReadCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return root.Open(strings.TrimPrefix(name, "go/"))
	})
	if err != nil {
		return err
	}
	if sum != r.tree {
		return locale.Errorf("Go SDK checksum mismatch: %s", "Go 工具链校验失败：%s", dir)
	}
	return nil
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
		sdk, err := r.install(ctx, cache, name, rawURL)
		if err == nil {
			return sdk, nil
		}
		errs = append(errs, err)
		if cfg, ok := progressFromContext(ctx); ok && i+1 < len(urls) {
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
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	client, err := downloadClient(ctx)
	if err != nil {
		return "", err
	}
	if cfg, ok := progressFromContext(ctx); ok {
		_, _ = fmt.Fprintf(cfg.out, cfg.lang.Text(
			"Downloading %s from %s…\n",
			"正在从 %s 下载 %s…\n",
		), cfg.lang.Text(name, urlHost(rawURL)), cfg.lang.Text(urlHost(rawURL), name))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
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
	writers := []io.Writer{file, hash}
	var prog *downloadProgress
	if cfg, ok := progressFromContext(ctx); ok {
		prog = &downloadProgress{cfg: cfg, total: res.ContentLength, startedAt: time.Now()}
		writers = append(writers, prog)
	}
	_, copyErr := io.Copy(io.MultiWriter(writers...), io.LimitReader(res.Body, 256<<20))
	if prog != nil {
		prog.finish()
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != r.archive {
		return "", locale.Errorf("download checksum mismatch: %s", "下载文件校验失败：%s", rawURL)
	}
	if cfg, ok := progressFromContext(ctx); ok {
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
		cmd := exec.CommandContext(ctx, "tar", "-xzf", archive, "-C", stage)
		cmd.Env = append(os.Environ(), "TAR_OPTIONS=", "COPYFILE_DISABLE=1")
		if msg, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("extract %s: %w\n%s", name, err, msg)
		}
	}
	sdk := filepath.Join(stage, "go")
	if err := r.verifyTree(ctx, sdk); err != nil {
		return "", err
	}
	if err := os.Rename(sdk, dest); err != nil {
		return "", err
	}
	return dest, nil
}
