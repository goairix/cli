package scaffold

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
)

type proxyContextKey struct{}

type goProxyContextKey struct{}

type proxySetting struct {
	configured bool
	url        string
}

// ContextWithGoProxy attaches a workspace GOPROXY value to ctx for child Go commands and probes.
func ContextWithGoProxy(ctx context.Context, goProxy string) context.Context {
	v := strings.TrimSpace(goProxy)
	if v == "" {
		return ctx
	}
	return context.WithValue(ctx, goProxyContextKey{}, v)
}

// GoProxyFromContext returns the workspace GOPROXY attached to ctx, or "".
func GoProxyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(goProxyContextKey{}).(string)
	return v
}

// ApplyGoProxyEnv applies the workspace GOPROXY from ctx to env, or returns env unchanged if unset.
func ApplyGoProxyEnv(ctx context.Context, env []string) []string {
	gp := GoProxyFromContext(ctx)
	if gp == "" {
		return env
	}
	out := slices.Clone(env)
	out = slices.DeleteFunc(out, func(entry string) bool {
		k, _, _ := strings.Cut(entry, "=")
		return k == "GOPROXY" || (runtime.GOOS == "windows" && strings.EqualFold(k, "GOPROXY"))
	})
	return append(out, "GOPROXY="+gp)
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

var defaultLocalProxyCandidates = []string{
	"http://127.0.0.1:7890",
	"http://127.0.0.1:7897",
}

// DetectLocalProxy silently probes any configured environment proxy followed by common local
// proxy ports (127.0.0.1:7890 and 127.0.0.1:7897) against probeURL, returning the first working
// proxy URL or "" if none succeeds. Probe failures never return an error.
func DetectLocalProxy(ctx context.Context, probeURL string) string {
	return detectProxyFromCandidates(ctx, probeURL, candidateProxies())
}

func candidateProxies() []string {
	var out []string
	if env := DefaultEnvProxy(); env != "" {
		if v, err := ValidateProxyURL(env); err == nil && v != "" {
			out = append(out, v)
		}
	}
	for _, c := range defaultLocalProxyCandidates {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func detectProxyFromCandidates(ctx context.Context, probeURL string, candidates []string) string {
	for _, candidate := range candidates {
		if ctx != nil && ctx.Err() != nil {
			return ""
		}
		if ProbeProxy(ctx, candidate, probeURL) {
			return candidate
		}
	}
	return ""
}

// GoModuleProbeURL returns the primary HTTP(S) Go module proxy URL to probe for Go module downloads,
// preferring any workspace GOPROXY attached to ctx over the process GOPROXY environment variable.
func GoModuleProbeURL(ctx context.Context) string {
	rawList := GoProxyFromContext(ctx)
	if rawList == "" {
		rawList = os.Getenv("GOPROXY")
	}
	for _, raw := range strings.FieldsFunc(rawList, func(r rune) bool { return r == ',' || r == '|' }) {
		raw = strings.TrimSpace(raw)
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return "https://proxy.golang.org"
}

// ProbeDirect checks whether probeURL is reachable directly (without any proxy)
// within a short timeout. Any network error or HTTP 5xx response returns false.
func ProbeDirect(ctx context.Context, probeURL string) bool {
	return probeEndpoint(ctx, nil, probeURL, 3*time.Second)
}

// ProbeProxy checks whether proxyURL is reachable and successfully proxies a lightweight
// HTTP GET (Range: bytes=0-0) request to probeURL. Closed local ports fail fast (<300ms
// via TCP dial); active proxies get up to two attempts to tolerate cold remote TLS handshakes.
func ProbeProxy(ctx context.Context, proxyURL, probeURL string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	u, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || u.Host == "" {
		return false
	}
	dialer := &net.Dialer{Timeout: 300 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return false
	}
	_ = conn.Close()
	for range 2 {
		if ctx.Err() != nil {
			return false
		}
		if probeEndpoint(ctx, u, probeURL, 5*time.Second) {
			return true
		}
	}
	return false
}

func probeEndpoint(ctx context.Context, proxyURL *url.URL, probeURL string, timeout time.Duration) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if probeURL == "" {
		probeURL = "https://dl.google.com/go/"
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	} else {
		tr.Proxy = nil
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode > 0 && resp.StatusCode < 500 && resp.StatusCode != http.StatusProxyAuthRequired
}
