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

func downloadClient(ctx context.Context) (*http.Client, error) {
	proxyStr, configured := scaffold.ProxySettingFromContext(ctx)
	if !configured {
		return http.DefaultClient, nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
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
	_, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(res.Body, 256<<20))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != r.archive {
		return "", locale.Errorf("download checksum mismatch: %s", "下载文件校验失败：%s", rawURL)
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
