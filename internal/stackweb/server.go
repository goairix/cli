// Package stackweb provides the embedded local Web management console for `goairix stack web`.
package stackweb

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goairix/cli/internal/check"
	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/stack"
)

// DefaultListen is the default loopback address for `goairix stack web`.
const DefaultListen = "127.0.0.1:18800"

//go:embed assets/*
var assetsFS embed.FS

// Options configures the local stack web console server.
type Options struct {
	Listen         string          // bind address (default DefaultListen)
	ExplicitListen bool            // true when user explicitly passed --listen
	NoBrowser      bool            // do not automatically open the system browser
	Lang           locale.Language // default UI language
	CLIVersion     string          // displayed in the UI header
	Out            io.Writer       // startup banner / status output
}

type consoleServer struct {
	ctx        context.Context
	root       string
	lang       locale.Language
	cliVersion string
	listenAddr string

	opMu      sync.Mutex
	activeOps map[string]string
}

type infraEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type overviewResponse struct {
	Timestamp  string                `json:"timestamp"`
	Status     stack.WorkspaceStatus `json:"status"`
	Routes     stack.RoutesReport    `json:"routes"`
	Consoles   []stack.OpenTarget    `json:"consoles"`
	InfraEdges []infraEdge           `json:"infra_edges"`
	ActiveOps  map[string]string     `json:"active_ops"`
}

type goToolchainResponse struct {
	Status stack.GoStatusReport `json:"status"`
	List   stack.GoListReport   `json:"list"`
}

type metaResponse struct {
	Name       string            `json:"name"`
	Root       string            `json:"root"`
	Lang       string            `json:"lang"`
	CLIVersion string            `json:"cli_version,omitempty"`
	Listen     string            `json:"listen,omitempty"`
	ActiveOps  map[string]string `json:"active_ops"`
}

type actionResult struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// NewHandler constructs the HTTP handler for the stack web console.
// Exported primarily for clean in-process testing.
func NewHandler(ctx context.Context, root string, opts Options) (http.Handler, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if _, err := stack.Load(absRoot); err != nil {
		return nil, err
	}
	lang := opts.Lang
	if lang == "" {
		lang = locale.English
	}
	srv := &consoleServer{
		ctx:        ctx,
		root:       absRoot,
		lang:       lang,
		cliVersion: opts.CLIVersion,
		listenAddr: opts.Listen,
		activeOps:  map[string]string{},
	}
	return srv.routes()
}

// Serve binds the loopback HTTP server, optionally opens the browser, and blocks until ctx is canceled.
func Serve(ctx context.Context, root string, opts Options) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	m, err := stack.Load(absRoot)
	if err != nil {
		return err
	}
	lang := opts.Lang
	if lang == "" {
		lang = locale.English
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	ln, addr, err := listenLoopback(opts.Listen, opts.ExplicitListen)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	srv := &consoleServer{
		ctx:        ctx,
		root:       absRoot,
		lang:       lang,
		cliVersion: opts.CLIVersion,
		listenAddr: addr,
		activeOps:  map[string]string{},
	}
	handler, err := srv.routes()
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	urlStr := browserURL(addr)
	if _, err := fmt.Fprintf(out, lang.Text(
		"Goairix Stack Web Console (%s)\n  URL:       %s\n  Workspace: %s\nPress Ctrl+C to stop the web console (running stack services are unaffected).\n",
		"Goairix Stack Web 管理控制台（%s）\n  访问地址：%s\n  工作区：  %s\n按 Ctrl+C 停止管理页面（不会影响已运行的 stack 服务）。\n",
	), m.Name, urlStr, absRoot); err != nil {
		return err
	}

	if !opts.NoBrowser {
		_ = stack.OpenBrowserURL(ctx, urlStr)
	}

	errCh := make(chan error, 1)
	go func() {
		if serr := httpServer.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			errCh <- serr
		}
		close(errCh)
	}()

	select {
	case serr := <-errCh:
		return serr
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		return nil
	}
}

func browserURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "http://" + listenAddr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func listenLoopback(requested string, explicit bool) (net.Listener, string, error) {
	addr := strings.TrimSpace(requested)
	if addr == "" {
		addr = DefaultListen
	}
	if explicit {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, "", locale.Errorf("failed to listen on %s: %v", "无法监听 %s：%v", addr, err)
		}
		return ln, ln.Addr().String(), nil
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		ln, lerr := net.Listen("tcp", addr)
		if lerr != nil {
			return nil, "", lerr
		}
		return ln, ln.Addr().String(), nil
	}
	basePort, err := strconv.Atoi(portStr)
	if err != nil || basePort <= 0 {
		basePort = 18800
	}
	var lastErr error
	for offset := range 20 {
		candidate := net.JoinHostPort(host, strconv.Itoa(basePort+offset))
		ln, lerr := net.Listen("tcp", candidate)
		if lerr == nil {
			return ln, ln.Addr().String(), nil
		}
		lastErr = lerr
	}
	return nil, "", locale.Errorf("failed to bind stack web port starting at %s: %v", "无法从 %s 起分配可用端口：%v", addr, lastErr)
}

func (s *consoleServer) routes() (http.Handler, error) {
	subFS, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/meta", s.handleMeta)
	mux.HandleFunc("GET /api/overview", s.handleOverview)
	mux.HandleFunc("GET /api/env", s.handleEnv)
	mux.HandleFunc("GET /api/check", s.handleCheck)
	mux.HandleFunc("GET /api/go", s.handleGo)
	mux.HandleFunc("GET /api/logs/stream", s.handleLogsStream)

	mux.HandleFunc("POST /api/actions/up", s.guardPost(s.handleActionUp))
	mux.HandleFunc("POST /api/actions/down", s.guardPost(s.handleActionDown))
	mux.HandleFunc("POST /api/actions/start", s.guardPost(s.handleActionStart))
	mux.HandleFunc("POST /api/actions/restart", s.guardPost(s.handleActionRestart))
	mux.HandleFunc("POST /api/actions/stop", s.guardPost(s.handleActionStop))

	fileServer := http.FileServer(http.FS(subFS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSONError(w, http.StatusNotFound, "unknown API endpoint")
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	})
	return mux, nil
}

// guardPost protects mutating endpoints from cross-origin browser requests.
func (s *consoleServer) guardPost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goairix-Request") != "1" {
			writeJSONError(w, http.StatusForbidden, "missing X-Goairix-Request header")
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if !isLocalOrigin(origin, r.Host) {
				writeJSONError(w, http.StatusForbidden, "cross-origin request rejected")
				return
			}
		}
		next(w, r)
	}
}

func isLocalOrigin(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, reqHost) {
		return true
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (s *consoleServer) requestLang(r *http.Request) locale.Language {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lang"))) {
	case "zh", "zh-cn":
		return locale.Chinese
	case "en":
		return locale.English
	default:
		return s.lang
	}
}

func (s *consoleServer) snapshotOps() map[string]string {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	out := make(map[string]string, len(s.activeOps))
	for k, v := range s.activeOps {
		out[k] = v
	}
	return out
}

func (s *consoleServer) beginOp(key, op string) (func(), bool) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if _, busy := s.activeOps[key]; busy {
		return nil, false
	}
	if key != "_workspace" {
		if _, wsBusy := s.activeOps["_workspace"]; wsBusy {
			return nil, false
		}
	} else if len(s.activeOps) > 0 {
		return nil, false
	}
	s.activeOps[key] = op
	return func() {
		s.opMu.Lock()
		delete(s.activeOps, key)
		s.opMu.Unlock()
	}, true
}

func (s *consoleServer) handleMeta(w http.ResponseWriter, r *http.Request) {
	m, err := stack.Load(s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, metaResponse{
		Name:       m.Name,
		Root:       s.root,
		Lang:       string(s.lang),
		CLIVersion: s.cliVersion,
		Listen:     s.listenAddr,
		ActiveOps:  s.snapshotOps(),
	})
}

func (s *consoleServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status, err := stack.CollectStatus(ctx, s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	routes, err := stack.InspectRoutes(s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	consoles, err := stack.ResolveOpenTargets(s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	if consoles == nil {
		consoles = []stack.OpenTarget{}
	}
	infraEdges := collectInfraEdges(s.root)
	writeJSON(w, http.StatusOK, overviewResponse{
		Timestamp:  time.Now().Format(time.RFC3339),
		Status:     status,
		Routes:     routes,
		Consoles:   consoles,
		InfraEdges: infraEdges,
		ActiveOps:  s.snapshotOps(),
	})
}

func collectInfraEdges(root string) []infraEdge {
	m, err := stack.Load(root)
	if err != nil {
		return []infraEdge{}
	}
	plan, err := stack.PreviewPlan(root, m)
	if err != nil {
		return []infraEdge{}
	}
	edges := make([]infraEdge, 0)
	seen := map[string]bool{}
	add := func(from, to, reason string) {
		key := from + "->" + to
		if seen[key] {
			return
		}
		seen[key] = true
		edges = append(edges, infraEdge{From: from, To: to, Reason: reason})
	}
	if m.GatewayEnabled() && m.EtcdEnabled() {
		if m.EffectiveGatewayConfigMode() == "etcd" || m.Gateway.EffectiveDiscovery() == "registry" {
			add("gateway", "etcd", "config/discovery")
		}
	}
	for _, svc := range plan.Services {
		if m.EtcdEnabled() {
			usesEtcd := svc.Binding.EffectiveConfigMode() == "etcd" ||
				svc.HasComponent("config-center") ||
				svc.HasComponent("registry") ||
				(m.GatewayEnabled() && m.Gateway.EffectiveDiscovery() == "registry" && svc.HasComponent("gateway"))
			if usesEtcd {
				add(svc.Alias, "etcd", "etcd")
			}
		}
		if svc.HasComponent("database") {
			driver := svc.EffectiveDatabaseDriver()
			switch {
			case driver == "mysql" && m.MySQLEnabled():
				add(svc.Alias, "mysql", "database")
			case driver == "postgres" && m.PostgresEnabled():
				add(svc.Alias, "postgres", "database")
			case m.PostgresEnabled():
				add(svc.Alias, "postgres", "database")
			case m.MySQLEnabled():
				add(svc.Alias, "mysql", "database")
			}
		}
		if m.RedisEnabled() && svc.HasComponent("redis") {
			add(svc.Alias, "redis", "redis")
		}
		if m.RabbitMQEnabled() && svc.HasComponent("mq") {
			add(svc.Alias, "rabbitmq", "mq")
		}
		if m.MinIOEnabled() && svc.HasComponent("storage") {
			add(svc.Alias, "minio", "storage")
		}
	}
	return edges
}

func (s *consoleServer) handleEnv(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		writeJSONError(w, http.StatusBadRequest, "missing target query parameter")
		return
	}
	info, err := stack.ResolveServiceEnv(s.root, target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, s.requestLang(r).Localize(err).Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *consoleServer) handleCheck(w http.ResponseWriter, r *http.Request) {
	report, err := check.CheckWorkspace(r.Context(), s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK     bool                  `json:"ok"`
		Report check.WorkspaceReport `json:"report"`
	}{
		OK:     report.OK(),
		Report: report,
	})
}

func (s *consoleServer) handleGo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	status, err := stack.CollectWorkspaceGoStatus(ctx, s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	list, err := stack.ListWorkspaceGoSDKs(ctx, s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, s.requestLang(r).Localize(err).Error())
		return
	}
	writeJSON(w, http.StatusOK, goToolchainResponse{
		Status: status,
		List:   list,
	})
}

func (s *consoleServer) handleActionUp(w http.ResponseWriter, r *http.Request) {
	lang := s.requestLang(r)
	var req struct {
		Targets []string `json:"targets"`
		Exclude []string `json:"exclude"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	done, ok := s.beginOp("_workspace", "starting")
	if !ok {
		writeJSONError(w, http.StatusConflict, lang.Text("another workspace operation is in progress", "工作区正在执行其他操作，请稍候"))
		return
	}
	defer done()

	var buf bytes.Buffer
	err := stack.Up(s.ctx, s.root, stack.UpOptions{
		Targets: req.Targets,
		Exclude: req.Exclude,
	}, lang, &buf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, actionResult{
			OK:     false,
			Action: "up",
			Output: buf.String(),
			Error:  lang.Localize(err).Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, actionResult{
		OK:     true,
		Action: "up",
		Output: buf.String(),
	})
}

func (s *consoleServer) handleActionDown(w http.ResponseWriter, r *http.Request) {
	lang := s.requestLang(r)
	var req struct {
		Clean bool `json:"clean"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	done, ok := s.beginOp("_workspace", "stopping")
	if !ok {
		writeJSONError(w, http.StatusConflict, lang.Text("another workspace operation is in progress", "工作区正在执行其他操作，请稍候"))
		return
	}
	defer done()

	var buf bytes.Buffer
	err := stack.Down(s.ctx, s.root, req.Clean, lang, &buf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, actionResult{
			OK:     false,
			Action: "down",
			Output: buf.String(),
			Error:  lang.Localize(err).Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, actionResult{
		OK:     true,
		Action: "down",
		Output: buf.String(),
	})
}

func (s *consoleServer) handleActionStart(w http.ResponseWriter, r *http.Request) {
	lang := s.requestLang(r)
	target, err := decodeTargetReq(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	done, ok := s.beginOp(target, "starting")
	if !ok {
		writeJSONError(w, http.StatusConflict, lang.Text("operation already in progress for "+target, target+" 正在执行其他操作"))
		return
	}
	defer done()

	var buf bytes.Buffer
	err = stack.Up(s.ctx, s.root, stack.UpOptions{Targets: []string{target}}, lang, &buf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, actionResult{
			OK:     false,
			Action: "start",
			Target: target,
			Output: buf.String(),
			Error:  lang.Localize(err).Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, actionResult{
		OK:     true,
		Action: "start",
		Target: target,
		Output: buf.String(),
	})
}

func (s *consoleServer) handleActionRestart(w http.ResponseWriter, r *http.Request) {
	lang := s.requestLang(r)
	target, err := decodeTargetReq(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	done, ok := s.beginOp(target, "restarting")
	if !ok {
		writeJSONError(w, http.StatusConflict, lang.Text("operation already in progress for "+target, target+" 正在执行其他操作"))
		return
	}
	defer done()

	var buf bytes.Buffer
	err = stack.Restart(s.ctx, s.root, target, lang, &buf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, actionResult{
			OK:     false,
			Action: "restart",
			Target: target,
			Output: buf.String(),
			Error:  lang.Localize(err).Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, actionResult{
		OK:     true,
		Action: "restart",
		Target: target,
		Output: buf.String(),
	})
}

func (s *consoleServer) handleActionStop(w http.ResponseWriter, r *http.Request) {
	lang := s.requestLang(r)
	target, err := decodeTargetReq(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	m, err := stack.Load(s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, lang.Localize(err).Error())
		return
	}
	if target == "gateway" {
		if !m.GatewayEnabled() {
			writeJSONError(w, http.StatusNotFound, lang.Text("gateway is not enabled", "当前工作区未启用托管网关"))
			return
		}
	} else if _, exists := m.Services[target]; !exists {
		writeJSONError(w, http.StatusNotFound, lang.Localize(locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", target)).Error())
		return
	}
	done, ok := s.beginOp(target, "stopping")
	if !ok {
		writeJSONError(w, http.StatusConflict, lang.Text("operation already in progress for "+target, target+" 正在执行其他操作"))
		return
	}
	defer done()

	var buf bytes.Buffer
	err = stack.StopService(s.ctx, s.root, target, lang, &buf)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, actionResult{
			OK:     false,
			Action: "stop",
			Target: target,
			Output: buf.String(),
			Error:  lang.Localize(err).Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, actionResult{
		OK:     true,
		Action: "stop",
		Target: target,
		Output: buf.String(),
	})
}

func decodeTargetReq(r *http.Request) (string, error) {
	var req struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		return "", err
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return "", errors.New("missing target")
	}
	return target, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
