package scaffold

import (
	"context"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

type proxyContextKey struct{}

type proxySetting struct {
	configured bool
	url        string
}

// ContextWithProxy attaches an explicit proxy choice to ctx for child HTTP clients and subprocesses.
// An empty proxyURL records an explicit direct (no-proxy) choice.
func ContextWithProxy(ctx context.Context, proxyURL string) context.Context {
	return context.WithValue(ctx, proxyContextKey{}, proxySetting{
		configured: true,
		url:        strings.TrimSpace(proxyURL),
	})
}

// ProxySettingFromContext returns the proxy URL attached to ctx and whether a proxy choice was explicitly recorded.
func ProxySettingFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	v, ok := ctx.Value(proxyContextKey{}).(proxySetting)
	if !ok {
		return "", false
	}
	return v.url, v.configured
}

// ProxyFromContext returns the proxy URL attached to ctx, or "".
func ProxyFromContext(ctx context.Context) string {
	url, _ := ProxySettingFromContext(ctx)
	return url
}

// DefaultEnvProxy returns the first non-empty proxy URL from standard environment variables.
func DefaultEnvProxy() string {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// ValidateProxyURL accepts an empty string (direct connection) or an http/https/socks5 proxy URL with a host.
func ValidateProxyURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return "", locale.Errorf("invalid proxy URL %q (example: http://127.0.0.1:7890)", "代理地址 %q 无效（示例：http://127.0.0.1:7890）", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return v, nil
	default:
		return "", locale.Errorf("unsupported proxy scheme %q (use http, https, or socks5)", "不支持的代理协议 %q（请使用 http、https 或 socks5）", u.Scheme)
	}
}

// ApplyProxyEnv returns a copy of env with standard HTTP/HTTPS/ALL proxy variables set to proxyURL.
// When proxyURL is empty, existing proxy variables are stripped so the child connects directly.
func ApplyProxyEnv(env []string, proxyURL string) []string {
	proxyURL = strings.TrimSpace(proxyURL)
	proxyKeys := []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"}
	out := slices.Clone(env)
	out = slices.DeleteFunc(out, func(entry string) bool {
		k, _, _ := strings.Cut(entry, "=")
		for _, pk := range proxyKeys {
			if k == pk || (runtime.GOOS == "windows" && strings.EqualFold(k, pk)) {
				return true
			}
		}
		return false
	})
	if proxyURL != "" {
		for _, pk := range proxyKeys {
			out = append(out, pk+"="+proxyURL)
		}
	}
	return out
}

// ApplyContextProxyEnv applies an explicit proxy choice from ctx to env, or returns env unchanged if unset.
func ApplyContextProxyEnv(ctx context.Context, env []string) []string {
	proxyURL, configured := ProxySettingFromContext(ctx)
	if !configured {
		return env
	}
	return ApplyProxyEnv(env, proxyURL)
}
