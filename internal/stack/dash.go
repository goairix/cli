package stack

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
)

// DashOptions configures the interactive workspace console (goairix stack dash / stack up --watch).
type DashOptions struct {
	Targets   []string // optional subset of aliases to follow
	Tail      int      // initial trailing lines per log file (default 50)
	TTY       bool
	WatchMode bool // true when launched by `stack up --watch`
}

type dashTab int

const (
	tabLogs dashTab = iota
	tabRoutes
	tabEnv
	tabInfra
)

const (
	maxLogLinesPerTarget = 5000
	dashSidebarWidth     = 28
	horizScrollStep      = 16
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiInverse = "\x1b[7m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiBlue    = "\x1b[34m"
	ansiMagenta = "\x1b[35m"
	ansiCyan    = "\x1b[36m"
	ansiWhite   = "\x1b[37m"
	ansiBgBlue  = "\x1b[44m"
	ansiBgGray  = "\x1b[48;5;236m"
	ansiHlMatch = "\x1b[43;30m"
)

var ansiPalette = []string{
	ansiCyan,
	ansiGreen,
	ansiYellow,
	ansiMagenta,
	ansiBlue,
	"\x1b[96m",
	"\x1b[92m",
	"\x1b[93m",
}

type dashItemKind int

const (
	itemAll dashItemKind = iota
	itemGateway
	itemService
	itemInfra
)

type dashItem struct {
	kind     dashItemKind
	alias    string
	label    string
	running  bool
	ready    bool
	building bool
	pid      int
	portInfo string
	route    string
	uiTarget string // openable via `o` (gateway/etcd/rabbitmq/minio)
}

type dashLogEntry struct {
	alias string
	color string
	text  string
}

type dashApp struct {
	root      string
	lang      locale.Language
	watchMode bool
	out       io.Writer
	termFD    int
	hasTTY    bool

	mu          sync.RWMutex
	width       int
	height      int
	workspace   string
	gatewayURL  string
	items       []dashItem
	selected    int
	activeTab   dashTab
	showHelp    bool
	searchMode  bool
	searchDraft string
	searchQuery string
	errorsOnly  bool
	wrapLines    bool
	horizOff     int // horizontal column offset when wrapLines == false
	scrollOff    int // visual lines scrolled up from bottom (0 = follow)
	maxScroll    atomic.Int64
	renderPaused atomic.Bool
	drawMu       sync.Mutex
	pagerPath    string
	toast       string
	toastAt     time.Time
	toastIsErr  bool

	logs       map[string][]dashLogEntry // per alias + "" for merged [ALL]
	colorByKey map[string]string
	routesRep  RoutesReport
	openList   []OpenTarget
	manifest   Manifest
	ports      AllocatedPorts
	plan       WorkspacePlan
	envCache   map[string]ServiceEnv

	dirtyCh chan struct{}

	// Injectable hooks for deterministic unit tests.
	restartFn func(ctx context.Context, alias string) error
	startFn   func(ctx context.Context, alias string) error
	stopFn    func(ctx context.Context, alias string) error
	openFn    func(ctx context.Context, target string) error
}

func newDashApp(root string, m Manifest, plan WorkspacePlan, ports AllocatedPorts, targets []string, lang locale.Language, out io.Writer, termFD int, hasTTY, watchMode bool) *dashApp {
	app := &dashApp{
		root:       root,
		lang:       lang,
		watchMode:  watchMode,
		out:        out,
		termFD:     termFD,
		hasTTY:     hasTTY,
		width:      120,
		height:     34,
		workspace:  m.Name,
		wrapLines:  true,
		logs:       map[string][]dashLogEntry{},
		colorByKey: map[string]string{},
		manifest:   m,
		ports:      ports,
		plan:       plan,
		envCache:   map[string]ServiceEnv{},
		dirtyCh:    make(chan struct{}, 1),
	}
	if m.GatewayEnabled() {
		app.gatewayURL = "http://" + m.Gateway.EffectiveListen()
	}
	app.items = buildDashItems(m, plan, ports, targets)
	colorIdx := 0
	for _, it := range app.items {
		switch it.kind {
		case itemService, itemGateway:
			app.colorByKey[it.alias] = ansiPalette[colorIdx%len(ansiPalette)]
			colorIdx++
		case itemInfra:
			app.colorByKey[it.alias] = ansiDim
		}
	}
	app.openList = buildOpenTargets(root, m, ports)
	if rep, err := InspectRoutes(root); err == nil {
		app.routesRep = rep
	}

	app.restartFn = func(ctx context.Context, alias string) error {
		return Restart(ctx, app.root, alias, app.lang, io.Discard)
	}
	app.startFn = func(ctx context.Context, alias string) error {
		return Up(ctx, app.root, UpOptions{Targets: []string{alias}}, app.lang, io.Discard)
	}
	app.stopFn = func(ctx context.Context, alias string) error {
		return StopService(ctx, app.root, alias, app.lang, io.Discard)
	}
	app.openFn = func(ctx context.Context, target string) error {
		return OpenUI(ctx, app.root, target, false, app.lang, io.Discard)
	}
	return app
}

func buildDashItems(m Manifest, plan WorkspacePlan, ports AllocatedPorts, filter []string) []dashItem {
	items := []dashItem{{kind: itemAll, alias: "", label: "ALL"}}
	include := func(alias string) bool {
		return len(filter) == 0 || slices.Contains(filter, alias)
	}
	if m.GatewayEnabled() && include("gateway") {
		items = append(items, dashItem{
			kind:     itemGateway,
			alias:    "gateway",
			label:    "gateway",
			portInfo: portOnly(m.Gateway.EffectiveListen()),
			uiTarget: "gateway",
		})
	}
	for _, s := range plan.Services {
		if !include(s.Alias) {
			continue
		}
		sp := ports.Services[s.Alias]
		var pParts []string
		if sp.HTTP > 0 {
			pParts = append(pParts, fmt.Sprintf(":%d", sp.HTTP))
		}
		if sp.GRPC > 0 {
			pParts = append(pParts, fmt.Sprintf("g:%d", sp.GRPC))
		}
		route := ""
		if s.Binding.Route != nil {
			route = s.Binding.Route.Prefix
		}
		items = append(items, dashItem{
			kind:     itemService,
			alias:    s.Alias,
			label:    s.Alias,
			portInfo: strings.Join(pParts, " "),
			route:    route,
		})
	}
	if m.EtcdEnabled() {
		items = append(items, dashItem{kind: itemInfra, alias: "etcd", label: "etcd", portInfo: fmt.Sprintf(":%d", ports.Etcd)})
		if m.EtcdUIEnabled() {
			items = append(items, dashItem{kind: itemInfra, alias: "etcd-manager", label: "etcd-ui", portInfo: fmt.Sprintf(":%d", ports.EtcdUI), uiTarget: "etcd"})
		}
	}
	if m.PostgresEnabled() {
		items = append(items, dashItem{kind: itemInfra, alias: "postgres", label: "postgres", portInfo: fmt.Sprintf(":%d", ports.Postgres)})
	}
	if m.MySQLEnabled() {
		items = append(items, dashItem{kind: itemInfra, alias: "mysql", label: "mysql", portInfo: fmt.Sprintf(":%d", ports.MySQL)})
	}
	if m.RedisEnabled() {
		items = append(items, dashItem{kind: itemInfra, alias: "redis", label: "redis", portInfo: fmt.Sprintf(":%d", ports.Redis)})
	}
	if m.RabbitMQEnabled() {
		ui := ""
		if m.RabbitMQLocal() {
			ui = "rabbitmq"
		}
		items = append(items, dashItem{kind: itemInfra, alias: "rabbitmq", label: "rabbitmq", portInfo: fmt.Sprintf(":%d", ports.RabbitMQ), uiTarget: ui})
	}
	if m.MinIOEnabled() {
		ui := ""
		if m.MinIOLocal() {
			ui = "minio"
		}
		items = append(items, dashItem{kind: itemInfra, alias: "minio", label: "minio", portInfo: fmt.Sprintf(":%d", ports.MinIO), uiTarget: ui})
	}
	return items
}

func portOnly(listen string) string {
	if idx := strings.LastIndex(listen, ":"); idx >= 0 {
		return listen[idx:]
	}
	return listen
}

func (a *dashApp) markDirty() {
	select {
	case a.dirtyCh <- struct{}{}:
	default:
	}
}

func (a *dashApp) setToast(msg string, isErr bool) {
	a.mu.Lock()
	a.toast = msg
	a.toastAt = time.Now()
	a.toastIsErr = isErr
	a.mu.Unlock()
	a.markDirty()
}

func (a *dashApp) setBuilding(alias string, building bool) {
	a.mu.Lock()
	for i := range a.items {
		if a.items[i].alias == alias {
			a.items[i].building = building
		}
	}
	a.mu.Unlock()
	a.markDirty()
}

func (a *dashApp) appendLog(alias, line string) {
	a.mu.Lock()
	color := a.colorByKey[alias]
	if color == "" {
		color = ansiCyan
	}
	entry := dashLogEntry{alias: alias, color: color, text: line}
	a.logs[alias] = appendCapped(a.logs[alias], entry, maxLogLinesPerTarget)
	// Merge service & gateway logs into [ALL].
	isInfra := false
	for _, it := range a.items {
		if it.alias == alias && it.kind == itemInfra {
			isInfra = true
			break
		}
	}
	if !isInfra {
		a.logs[""] = appendCapped(a.logs[""], entry, maxLogLinesPerTarget)
	}
	a.mu.Unlock()
	a.markDirty()
}

func appendCapped(s []dashLogEntry, e dashLogEntry, limit int) []dashLogEntry {
	if len(s) >= limit {
		copy(s, s[len(s)-limit+1:])
		s[limit-1] = e
		return s[:limit]
	}
	return append(s, e)
}

func (a *dashApp) refreshSize() {
	if !a.hasTTY {
		return
	}
	if w, h, err := term.GetSize(a.termFD); err == nil && w > 20 && h > 10 {
		a.mu.Lock()
		changed := a.width != w || a.height != h
		a.width, a.height = w, h
		a.mu.Unlock()
		if changed {
			a.markDirty()
		}
	}
}

func (a *dashApp) refreshStatus() {
	store, err := loadPIDStore(a.root)
	if err != nil {
		return
	}
	a.mu.Lock()
	ports := a.ports
	m := a.manifest
	for i := range a.items {
		it := &a.items[i]
		switch it.kind {
		case itemGateway:
			rec, ok := store.Processes["gateway"]
			it.running = ok && processAlive(rec.PID)
			if it.running {
				it.pid = rec.PID
				it.ready = tcpReachable(m.Gateway.EffectiveListen())
			} else {
				it.pid = 0
				it.ready = false
			}
		case itemService:
			rec, ok := store.Processes[it.alias]
			it.running = ok && processAlive(rec.PID)
			if it.running {
				it.pid = rec.PID
				it.ready = servicePortsReachable(rec.Ports)
			} else {
				it.pid = 0
				it.ready = false
			}
		case itemInfra:
			addr := a.infraAddrLocked(it.alias, m, ports)
			up := addr != "" && tcpReachable(addr)
			it.running = up
			it.ready = up
		}
	}
	a.mu.Unlock()
	a.markDirty()
}

func (a *dashApp) infraAddrLocked(alias string, m Manifest, ports AllocatedPorts) string {
	switch alias {
	case "etcd":
		if ports.Etcd > 0 {
			return fmt.Sprintf("127.0.0.1:%d", ports.Etcd)
		}
	case "etcd-manager":
		if ports.EtcdUI > 0 {
			return fmt.Sprintf("127.0.0.1:%d", ports.EtcdUI)
		}
	case "postgres":
		if m.PostgresEnabled() && ports.Postgres > 0 {
			return fmt.Sprintf("%s:%d", m.Infra.Postgres.EffectiveHost(), ports.Postgres)
		}
	case "mysql":
		if m.MySQLEnabled() && ports.MySQL > 0 {
			return fmt.Sprintf("%s:%d", m.Infra.MySQL.EffectiveHost(), ports.MySQL)
		}
	case "redis":
		if m.RedisEnabled() && ports.Redis > 0 {
			return fmt.Sprintf("%s:%d", m.Infra.Redis.EffectiveHost(), ports.Redis)
		}
	case "rabbitmq":
		if m.RabbitMQEnabled() && ports.RabbitMQ > 0 {
			return fmt.Sprintf("%s:%d", m.Infra.RabbitMQ.EffectiveHost(), ports.RabbitMQ)
		}
	case "minio":
		if m.MinIOEnabled() && ports.MinIO > 0 {
			return fmt.Sprintf("%s:%d", m.Infra.MinIO.EffectiveHost(), ports.MinIO)
		}
	}
	return ""
}

func (a *dashApp) fetchInfraLogsAsync(ctx context.Context, alias string) {
	composePath := composeFilePath(a.root)
	if _, err := os.Stat(composePath); err != nil {
		return
	}
	go func() {
		out, err := runDocker(ctx, "compose", "-f", composePath, "logs", "--no-color", "--tail", "80", alias)
		if err != nil {
			return
		}
		a.mu.Lock()
		a.logs[alias] = nil
		for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
			if line == "" {
				continue
			}
			a.logs[alias] = appendCapped(a.logs[alias], dashLogEntry{alias: alias, color: ansiDim, text: line}, maxLogLinesPerTarget)
		}
		a.mu.Unlock()
		a.markDirty()
	}()
}

func (a *dashApp) loadServiceEnvAsync(alias string) {
	a.mu.RLock()
	_, cached := a.envCache[alias]
	a.mu.RUnlock()
	if cached || alias == "" {
		return
	}
	go func() {
		if info, err := ResolveServiceEnv(a.root, alias); err == nil {
			a.mu.Lock()
			a.envCache[alias] = info
			a.mu.Unlock()
			a.markDirty()
		}
	}()
}

// startLogTailers tails .goairix/logs/<alias>.log for all services and gateway.
func (a *dashApp) startLogTailers(ctx context.Context, tailLines int) *sync.WaitGroup {
	if tailLines <= 0 {
		tailLines = 50
	}
	var wg sync.WaitGroup
	for _, it := range a.items {
		if it.kind != itemService && it.kind != itemGateway {
			continue
		}
		logPath := filepath.Join(a.root, ".goairix", "logs", it.alias+".log")
		wg.Add(1)
		go func(alias, path string) {
			defer wg.Done()
			a.tailOneLog(ctx, alias, path, tailLines)
		}(it.alias, logPath)
	}
	return &wg
}

func (a *dashApp) tailOneLog(ctx context.Context, alias, logPath string, tailLines int) {
	var offset int64
	initialized := false
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	readNew := func() {
		f, err := os.Open(logPath)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return
		}
		if !initialized {
			initialized = true
			for _, line := range readLastLines(f, tailLines) {
				a.appendLog(alias, line)
			}
			offset = info.Size()
			return
		}
		if info.Size() < offset {
			offset = 0
		}
		if info.Size() == offset {
			return
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			a.appendLog(alias, sc.Text())
		}
		if pos, err := f.Seek(0, io.SeekCurrent); err == nil {
			offset = pos
		}
	}

	readNew()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			readNew()
		}
	}
}

func readLastLines(r io.Reader, n int) []string {
	if n <= 0 {
		return nil
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	ring := make([]string, 0, n)
	for sc.Scan() {
		line := sc.Text()
		if len(ring) < n {
			ring = append(ring, line)
		} else {
			copy(ring, ring[1:])
			ring[n-1] = line
		}
	}
	return ring
}

type keyEvent struct {
	kind string // "char", "up", "down", "left", "right", "pgup", "pgdn", "home", "end", "enter", "esc", "backspace", "tab", "ctrl-c"
	r    rune
}

// handleEvent processes one parsed keyboard event and returns true if the user requested exit.
func (a *dashApp) handleEvent(ctx context.Context, ev keyEvent) bool {
	a.mu.Lock()
	if ev.kind == "ctrl-c" {
		a.mu.Unlock()
		return true
	}

	// Help overlay dismisses on Esc, ?, h, q.
	if a.showHelp {
		if ev.kind == "esc" || ev.r == '?' || ev.r == 'h' || ev.r == 'q' {
			a.showHelp = false
		}
		a.mu.Unlock()
		a.markDirty()
		return false
	}

	// Interactive search prompt mode.
	if a.searchMode {
		switch ev.kind {
		case "esc":
			a.searchMode = false
			a.searchDraft = ""
			a.searchQuery = ""
			a.scrollOff = 0
		case "enter":
			a.searchMode = false
			a.searchQuery = strings.TrimSpace(a.searchDraft)
			a.scrollOff = 0
		case "backspace":
			if len(a.searchDraft) > 0 {
				_, size := utf8.DecodeLastRuneInString(a.searchDraft)
				a.searchDraft = a.searchDraft[:len(a.searchDraft)-size]
			}
		case "char":
			if ev.r >= 32 {
				a.searchDraft += string(ev.r)
			}
		}
		a.mu.Unlock()
		a.markDirty()
		return false
	}

	curItem := a.selectedItemLocked()

	switch {
	case ev.kind == "char" && (ev.r == 'q' || ev.r == 'Q'):
		a.mu.Unlock()
		return true
	case ev.kind == "char" && (ev.r == '?' || ev.r == 'h'):
		a.showHelp = true
	case ev.kind == "up" || (ev.kind == "char" && ev.r == 'k'):
		if a.selected > 0 {
			a.selected--
			a.scrollOff = 0
		}
		next := a.selectedItemLocked()
		a.mu.Unlock()
		a.onItemFocused(ctx, next)
		a.markDirty()
		return false
	case ev.kind == "down" || (ev.kind == "char" && ev.r == 'j'):
		if a.selected < len(a.items)-1 {
			a.selected++
			a.scrollOff = 0
		}
		next := a.selectedItemLocked()
		a.mu.Unlock()
		a.onItemFocused(ctx, next)
		a.markDirty()
		return false
	case ev.kind == "tab" || ev.kind == "right":
		a.activeTab = (a.activeTab + 1) % 4
		a.scrollOff = 0
		tab := a.activeTab
		a.mu.Unlock()
		a.onTabFocused(curItem, tab)
		a.markDirty()
		return false
	case ev.kind == "left":
		a.activeTab = (a.activeTab + 3) % 4
		a.scrollOff = 0
		tab := a.activeTab
		a.mu.Unlock()
		a.onTabFocused(curItem, tab)
		a.markDirty()
		return false
	case ev.kind == "char" && ev.r == 'l':
		a.activeTab = tabLogs
		a.scrollOff = 0
	case ev.kind == "char" && ev.r == 't':
		a.activeTab = tabRoutes
		a.scrollOff = 0
	case ev.kind == "char" && ev.r == 'e':
		a.activeTab = tabEnv
		a.scrollOff = 0
		a.mu.Unlock()
		a.onTabFocused(curItem, tabEnv)
		a.markDirty()
		return false
	case ev.kind == "char" && ev.r == 'i':
		a.activeTab = tabInfra
		a.scrollOff = 0
	case ev.kind == "pgup" || (ev.kind == "char" && ev.r == '['):
		a.scrollOff += 10
		if m := int(a.maxScroll.Load()); m > 0 && a.scrollOff > m {
			a.scrollOff = m
		}
	case ev.kind == "pgdn" || (ev.kind == "char" && ev.r == ']'):
		a.scrollOff = max(0, a.scrollOff-10)
	case ev.kind == "home" || (ev.kind == "char" && ev.r == 'g'):
		if m := int(a.maxScroll.Load()); m > 0 {
			a.scrollOff = m
		} else {
			a.scrollOff = maxLogLinesPerTarget
		}
	case ev.kind == "end" || (ev.kind == "char" && ev.r == 'G'):
		a.scrollOff = 0
	case ev.kind == "char" && (ev.r == 'w' || ev.r == 'W'):
		a.wrapLines = !a.wrapLines
		a.horizOff = 0
		a.scrollOff = 0
		if a.wrapLines {
			a.toast = a.lang.Text("Log line wrapping: ON", "日志自动折行：开启")
		} else {
			a.toast = a.lang.Text("Log line wrapping: OFF (use < / > to scroll horizontally)", "日志自动折行：关闭（按 < / > 左右滚动）")
		}
		a.toastAt = time.Now()
		a.toastIsErr = false
	case ev.kind == "char" && (ev.r == '<' || ev.r == ','):
		if !a.wrapLines {
			a.horizOff = max(0, a.horizOff-horizScrollStep)
		}
	case ev.kind == "char" && (ev.r == '>' || ev.r == '.'):
		if !a.wrapLines {
			a.horizOff += horizScrollStep
		}
	case ev.kind == "char" && (ev.r == 'v' || ev.r == 'V'):
		if curItem.kind != itemService && curItem.kind != itemGateway {
			a.toast = a.lang.Text("Select a service or gateway first, then press 'v' to open its full log file", "请先选中具体服务或网关，再按 v 用系统分页器查看完整日志文件")
			a.toastAt = time.Now()
			a.toastIsErr = true
			break
		}
		logPath := filepath.Join(a.root, ".goairix", "logs", curItem.alias+".log")
		if _, err := os.Stat(logPath); err != nil {
			a.toast = fmt.Sprintf(a.lang.Text("Log file not found: %s", "未找到日志文件：%s"), logPath)
			a.toastAt = time.Now()
			a.toastIsErr = true
			break
		}
		a.pagerPath = logPath
		a.mu.Unlock()
		return true
	case ev.kind == "char" && ev.r == '/':
		a.activeTab = tabLogs
		a.searchMode = true
		a.searchDraft = a.searchQuery
	case ev.kind == "esc":
		if a.searchQuery != "" || a.errorsOnly {
			a.searchQuery = ""
			a.errorsOnly = false
			a.scrollOff = 0
		}
	case ev.kind == "char" && ev.r == 'E':
		a.errorsOnly = !a.errorsOnly
		a.scrollOff = 0
	case ev.kind == "char" && ev.r == 'c':
		a.logs[curItem.alias] = nil
		a.scrollOff = 0
		a.toast = a.lang.Text("Cleared logs for current view", "已清空当前视图日志")
		a.toastAt = time.Now()
		a.toastIsErr = false
	case ev.kind == "char" && ev.r == 'r':
		a.mu.Unlock()
		a.triggerRestart(ctx, curItem, false)
		return false
	case ev.kind == "char" && ev.r == 'R':
		a.mu.Unlock()
		a.triggerRestart(ctx, curItem, true)
		return false
	case ev.kind == "char" && ev.r == 'u':
		a.mu.Unlock()
		a.triggerStart(ctx, curItem)
		return false
	case ev.kind == "char" && ev.r == 'x':
		a.mu.Unlock()
		a.triggerStop(ctx, curItem)
		return false
	case ev.kind == "char" && ev.r == 'o':
		a.mu.Unlock()
		a.triggerOpenUI(ctx, curItem)
		return false
	case ev.kind == "char" && ev.r >= '0' && ev.r <= '9':
		idx := int(ev.r - '0')
		if idx < len(a.items) {
			a.selected = idx
			a.scrollOff = 0
			next := a.selectedItemLocked()
			a.mu.Unlock()
			a.onItemFocused(ctx, next)
			a.markDirty()
			return false
		}
	}

	a.mu.Unlock()
	a.markDirty()
	return false
}

func (a *dashApp) selectedItemLocked() dashItem {
	if len(a.items) == 0 {
		return dashItem{kind: itemAll, label: "ALL"}
	}
	if a.selected < 0 || a.selected >= len(a.items) {
		a.selected = 0
	}
	return a.items[a.selected]
}

func (a *dashApp) onItemFocused(ctx context.Context, it dashItem) {
	switch it.kind {
	case itemInfra:
		a.fetchInfraLogsAsync(ctx, it.alias)
	case itemService, itemGateway:
		a.loadServiceEnvAsync(it.alias)
	}
}

func (a *dashApp) onTabFocused(it dashItem, tab dashTab) {
	if tab == tabEnv && (it.kind == itemService || it.kind == itemGateway) {
		a.loadServiceEnvAsync(it.alias)
	}
	if tab == tabRoutes {
		go func() {
			if rep, err := InspectRoutes(a.root); err == nil {
				a.mu.Lock()
				a.routesRep = rep
				a.mu.Unlock()
				a.markDirty()
			}
		}()
	}
}

func (a *dashApp) triggerRestart(ctx context.Context, it dashItem, all bool) {
	if !all && it.kind == itemInfra {
		a.fetchInfraLogsAsync(ctx, it.alias)
		a.setToast(fmt.Sprintf(a.lang.Text("Refreshed %s container logs", "已刷新 %s 容器日志"), it.alias), false)
		return
	}
	var targets []string
	if all || it.kind == itemAll {
		a.mu.RLock()
		for _, item := range a.items {
			if item.kind == itemService || item.kind == itemGateway {
				targets = append(targets, item.alias)
			}
		}
		a.mu.RUnlock()
	} else {
		targets = []string{it.alias}
	}
	for _, alias := range targets {
		a.setBuilding(alias, true)
		a.setToast(fmt.Sprintf(a.lang.Text("Rebuilding & restarting %s…", "正在重新编译并重启 %s…"), alias), false)
		go func(name string) {
			err := a.restartFn(ctx, name)
			a.setBuilding(name, false)
			if err != nil {
				a.setToast(fmt.Sprintf(a.lang.Text("Restart %s failed: %v", "%s 重启失败：%v"), name, err), true)
			} else {
				a.setToast(fmt.Sprintf(a.lang.Text("Restarted %s", "已重启 %s"), name), false)
			}
			a.refreshStatus()
		}(alias)
	}
}

func (a *dashApp) triggerStart(ctx context.Context, it dashItem) {
	if it.kind != itemService && it.kind != itemGateway {
		a.setToast(a.lang.Text("Select a service or gateway to start", "请先选中一个业务服务或网关再启动"), true)
		return
	}
	a.setBuilding(it.alias, true)
	a.setToast(fmt.Sprintf(a.lang.Text("Starting %s…", "正在启动 %s…"), it.alias), false)
	go func(name string) {
		err := a.startFn(ctx, name)
		a.setBuilding(name, false)
		if err != nil {
			a.setToast(fmt.Sprintf(a.lang.Text("Start %s failed: %v", "启动 %s 失败：%v"), name, err), true)
		} else {
			a.setToast(fmt.Sprintf(a.lang.Text("Started %s", "已启动 %s"), name), false)
		}
		a.refreshStatus()
	}(it.alias)
}

func (a *dashApp) triggerStop(ctx context.Context, it dashItem) {
	if it.kind != itemService && it.kind != itemGateway {
		a.setToast(a.lang.Text("Select a service or gateway to stop (useful for IDE debugging)", "请先选中一个业务服务或网关再停止（方便 IDE 断点调试）"), true)
		return
	}
	a.setToast(fmt.Sprintf(a.lang.Text("Stopping %s…", "正在停止 %s…"), it.alias), false)
	go func(name string) {
		err := a.stopFn(ctx, name)
		if err != nil {
			a.setToast(fmt.Sprintf(a.lang.Text("Stop %s failed: %v", "停止 %s 失败：%v"), name, err), true)
		} else {
			a.setToast(fmt.Sprintf(a.lang.Text("Stopped %s (ready for IDE debug)", "已停止 %s（现在可在 IDE 中断点调试）"), name), false)
		}
		a.refreshStatus()
	}(it.alias)
}

func (a *dashApp) triggerOpenUI(ctx context.Context, it dashItem) {
	target := it.uiTarget
	if target == "" {
		a.mu.RLock()
		if len(a.openList) > 0 {
			target = a.openList[0].Name
		}
		a.mu.RUnlock()
	}
	if target == "" {
		a.setToast(a.lang.Text("No web UI configured for this workspace", "当前工作区未启用任何 Web 控制台"), true)
		return
	}
	go func() {
		if err := a.openFn(ctx, target); err != nil {
			a.setToast(fmt.Sprintf(a.lang.Text("Open %s failed: %v", "打开 %s 失败：%v"), target, err), true)
		} else {
			a.setToast(fmt.Sprintf(a.lang.Text("Opened %s in browser", "已在浏览器打开 %s"), target), false)
		}
	}()
}

// renderFrame renders the full split-pane TUI into a single buffer to eliminate flicker.
func (a *dashApp) renderFrame() string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	w := max(60, a.width)
	h := max(16, a.height)
	sideW := min(dashSidebarWidth, w/3)
	rightW := w - sideW - 1
	bodyH := h - 3 // header (1) + toast (1) + footer (1)

	var buf strings.Builder
	buf.Grow(w * h * 2)
	buf.WriteString("\x1b[H") // cursor home

	// 1. Header bar
	upCount, totalSvc := 0, 0
	for _, it := range a.items {
		if it.kind == itemService || it.kind == itemGateway {
			totalSvc++
			if it.running {
				upCount++
			}
		}
	}
	modeTag := "DASH"
	if a.watchMode {
		modeTag = "WATCH"
	}
	gwPart := ""
	if a.gatewayURL != "" {
		gwPart = "  gw: " + a.gatewayURL
	}
	headerLeft := fmt.Sprintf(" goairix %s | %s%s | UP %d/%d", modeTag, a.workspace, gwPart, upCount, totalSvc)
	headerRight := time.Now().Format("15:04:05 ")
	gap := max(1, w-displayWidth(headerLeft)-displayWidth(headerRight))
	headerLine := truncateDisplay(headerLeft+strings.Repeat(" ", gap)+headerRight, w)
	buf.WriteString(ansiBgBlue + ansiBold + ansiWhite + padDisplay(headerLine, w) + ansiReset + "\x1b[K\r\n")

	// Build left sidebar lines and right pane lines.
	leftLines := a.renderSidebarLocked(sideW, bodyH)
	rightLines := a.renderRightPaneLocked(rightW, bodyH)

	for row := 0; row < bodyH; row++ {
		left := ""
		if row < len(leftLines) {
			left = leftLines[row]
		}
		right := ""
		if row < len(rightLines) {
			right = rightLines[row]
		}
		buf.WriteString(left)
		buf.WriteString(ansiDim + "│" + ansiReset)
		buf.WriteString(right)
		buf.WriteString("\x1b[K\r\n")
	}

	// Toast / search bar
	var statusLine string
	switch {
	case a.searchMode:
		statusLine = fmt.Sprintf(a.lang.Text(" /%s_   (Enter: apply, Esc: clear)", " 搜索：/%s_   （Enter 确认，Esc 清空）"), a.searchDraft)
		buf.WriteString(ansiHlMatch + padDisplay(truncateDisplay(statusLine, w), w) + ansiReset + "\x1b[K\r\n")
	case a.toast != "" && time.Since(a.toastAt) < 8*time.Second:
		color := ansiGreen
		if a.toastIsErr {
			color = ansiRed
		}
		buf.WriteString(color + " " + padDisplay(truncateDisplay(a.toast, w-1), w-1) + ansiReset + "\x1b[K\r\n")
	default:
		cur := a.selectedItemLocked()
		hint := fmt.Sprintf(" %s: %s", a.lang.Text("Selected", "当前选中"), cur.label)
		if cur.pid > 0 {
			hint += fmt.Sprintf(" (PID %d)", cur.pid)
		}
		if cur.route != "" {
			hint += "  route=" + cur.route
		}
		buf.WriteString(ansiDim + padDisplay(truncateDisplay(hint, w), w) + ansiReset + "\x1b[K\r\n")
	}

	// Footer hotkey bar
	footer := a.lang.Text(
		" ↑↓/jk Select  Tab View  w Wrap  </> Horiz  v FullLog  / Search  E ErrOnly  r Restart  u/x Start/Stop  ? Help  q Quit",
		" ↑↓/jk 切换  Tab 视图  w 折行  </> 水平滚  v 完整日志  / 搜索  E 错误  r 重启  u/x 启停  ? 帮助  q 退出",
	)
	buf.WriteString(ansiBgGray + ansiWhite + padDisplay(truncateDisplay(footer, w), w) + ansiReset + "\x1b[K")

	if a.showHelp {
		a.renderHelpOverlayLocked(&buf, w, h)
	}
	return buf.String()
}

func (a *dashApp) renderSidebarLocked(width, height int) []string {
	lines := make([]string, 0, height)
	addHeader := func(title string) {
		lines = append(lines, ansiBold+ansiDim+padDisplay(truncateDisplay(" "+title, width), width)+ansiReset)
	}
	addedSvcHeader := false
	addedInfraHeader := false
	for idx, it := range a.items {
		if (it.kind == itemGateway || it.kind == itemService) && !addedSvcHeader {
			addHeader(a.lang.Text("SERVICES", "服务与网关"))
			addedSvcHeader = true
		}
		if it.kind == itemInfra && !addedInfraHeader {
			addHeader(a.lang.Text("INFRA", "中间件"))
			addedInfraHeader = true
		}

		dot := "*"
		dotColor := ansiCyan
		if it.kind != itemAll {
			switch {
			case it.building:
				dot = "◐"
				dotColor = ansiYellow
			case it.running && it.ready:
				dot = "●"
				dotColor = ansiGreen
			case it.running:
				dot = "●"
				dotColor = ansiYellow
			default:
				dot = "○"
				dotColor = ansiRed
			}
		}

		numPrefix := "  "
		if idx < 10 {
			numPrefix = fmt.Sprintf("%d ", idx)
		}
		rightTag := it.portInfo
		if it.kind == itemAll {
			rightTag = a.lang.Text("all", "全部")
		}
		leftPart := fmt.Sprintf(" %s%s %s", numPrefix, dot, it.label)
		maxLabel := width - displayWidth(rightTag) - 2
		if maxLabel < 8 {
			rightTag = ""
			maxLabel = width - 1
		}
		leftClip := truncateDisplay(leftPart, maxLabel)
		padSpaces := max(1, width-displayWidth(leftClip)-displayWidth(rightTag)-1)
		rawRow := leftClip + strings.Repeat(" ", padSpaces) + rightTag + " "
		rawRow = padDisplay(truncateDisplay(rawRow, width), width)

		if idx == a.selected {
			lines = append(lines, ansiInverse+ansiBold+rawRow+ansiReset)
		} else {
			// Colorize the status dot without breaking alignment.
			colored := strings.Replace(rawRow, dot, dotColor+dot+ansiReset, 1)
			lines = append(lines, colored)
		}
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return lines[:height]
}

func (a *dashApp) renderRightPaneLocked(width, height int) []string {
	lines := make([]string, 0, height)
	tabs := []struct {
		id    dashTab
		label string
	}{
		{tabLogs, a.lang.Text("[l] Logs", "[l] 日志")},
		{tabRoutes, a.lang.Text("[t] Routes", "[t] 路由拓扑")},
		{tabEnv, a.lang.Text("[e] Config/Env", "[e] 配置与环境")},
		{tabInfra, a.lang.Text("[i] Infra", "[i] 中间件")},
	}
	var tabBar strings.Builder
	tabBar.WriteByte(' ')
	usedW := 1
	for _, tb := range tabs {
		seg := " " + tb.label + " "
		segW := displayWidth(seg)
		if usedW+segW > width {
			break
		}
		if tb.id == a.activeTab {
			tabBar.WriteString(ansiInverse + ansiBold + seg + ansiReset)
		} else {
			tabBar.WriteString(ansiDim + seg + ansiReset)
		}
		tabBar.WriteByte(' ')
		usedW += segW + 1
	}
	if usedW < width {
		tabBar.WriteString(strings.Repeat(" ", width-usedW))
	}
	lines = append(lines, tabBar.String())
	lines = append(lines, ansiDim+strings.Repeat("─", width)+ansiReset)

	contentH := max(1, height-2)
	var content []string
	switch a.activeTab {
	case tabLogs:
		content = a.renderLogsTabLocked(width, contentH)
	case tabRoutes:
		content = a.renderRoutesTabLocked(width, contentH)
	case tabEnv:
		content = a.renderEnvTabLocked(width, contentH)
	case tabInfra:
		content = a.renderInfraTabLocked(width, contentH)
	}
	lines = append(lines, content...)
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return lines[:height]
}

func (a *dashApp) renderLogsTabLocked(width, height int) []string {
	cur := a.selectedItemLocked()
	entries := a.logs[cur.alias]

	// Filter entries by search query and errorsOnly flag.
	qLower := strings.ToLower(a.searchQuery)
	filtered := make([]dashLogEntry, 0, len(entries))
	for _, e := range entries {
		if a.errorsOnly && !isErrorOrWarnLine(e.text) {
			continue
		}
		if qLower != "" && !strings.Contains(strings.ToLower(e.text), qLower) && !strings.Contains(strings.ToLower(e.alias), qLower) {
			continue
		}
		filtered = append(filtered, e)
	}

	avail := max(1, height-1)
	renderHeader := func(scrollOff int) string {
		modeBadge := ansiGreen + "[FOLLOW]" + ansiReset
		if scrollOff > 0 {
			modeBadge = fmt.Sprintf(ansiYellow+"[PAUSED -%d]"+ansiReset, scrollOff)
		}
		wrapBadge := ansiCyan + "[WRAP]" + ansiReset
		if !a.wrapLines {
			if a.horizOff > 0 {
				wrapBadge = fmt.Sprintf(ansiDim+"[NOWRAP +%d]"+ansiReset, a.horizOff)
			} else {
				wrapBadge = ansiDim + "[NOWRAP]" + ansiReset
			}
		}
		badges := fmt.Sprintf(" %s (%d/%d) %s %s", cur.label, len(filtered), len(entries), modeBadge, wrapBadge)
		if a.errorsOnly {
			badges += " " + ansiRed + "[ERR/WARN]" + ansiReset
		}
		if a.searchQuery != "" {
			badges += " " + ansiHlMatch + " /" + a.searchQuery + " " + ansiReset
		}
		return padANSI(badges, width)
	}

	if len(filtered) == 0 {
		a.maxScroll.Store(0)
		msg := a.lang.Text(" (no log lines yet — waiting for output…)", " （暂无日志输出，等待中…）")
		if cur.kind == itemInfra {
			msg = a.lang.Text(" (press 'r' to refresh container logs)", " （按 r 刷新中间件容器日志）")
		}
		return []string{
			renderHeader(0),
			ansiDim + padDisplay(truncateDisplay(msg, width), width) + ansiReset,
		}
	}

	type visualRow struct {
		prefix   string
		chunk    string
		fullLine string
	}

	var rows []visualRow
	var maxOff, scrollOff int
	if !a.wrapLines {
		// 1:1 mapping between filtered entries and visual rows: only slice the visible viewport.
		maxOff = max(0, len(filtered)-avail)
		a.maxScroll.Store(int64(maxOff))
		scrollOff = min(a.scrollOff, maxOff)
		end := len(filtered) - scrollOff
		start := max(0, end-avail)
		rows = make([]visualRow, 0, end-start)
		for _, e := range filtered[start:end] {
			prefixPlain := ""
			prefixColored := ""
			if cur.kind == itemAll {
				prefixPlain = "[" + e.alias + "] "
				prefixColored = e.color + prefixPlain + ansiReset
			}
			clean := sanitizeLogLine(e.text)
			bodyMax := max(4, width-displayWidth(prefixPlain)-1)
			rows = append(rows, visualRow{
				prefix:   prefixColored,
				chunk:    sliceDisplayFrom(clean, a.horizOff, bodyMax),
				fullLine: clean,
			})
		}
	} else {
		allRows := make([]visualRow, 0, len(filtered))
		for _, e := range filtered {
			prefixPlain := ""
			prefixColored := ""
			if cur.kind == itemAll {
				prefixPlain = "[" + e.alias + "] "
				prefixColored = e.color + prefixPlain + ansiReset
			}
			clean := sanitizeLogLine(e.text)
			bodyMax := max(4, width-displayWidth(prefixPlain)-1)
			contIndent := "  "
			if cur.kind == itemAll {
				contIndent = strings.Repeat(" ", min(displayWidth(prefixPlain), max(2, width/4)))
			}
			contMax := max(4, width-displayWidth(contIndent)-1)
			chunks := wrapDisplayWithCont(clean, bodyMax, contMax)
			for i, ch := range chunks {
				pfx := contIndent
				if i == 0 {
					pfx = prefixColored
				}
				allRows = append(allRows, visualRow{prefix: pfx, chunk: ch, fullLine: clean})
			}
		}
		maxOff = max(0, len(allRows)-avail)
		a.maxScroll.Store(int64(maxOff))
		scrollOff = min(a.scrollOff, maxOff)
		end := len(allRows) - scrollOff
		start := max(0, end-avail)
		rows = allRows[start:end]
	}

	lines := make([]string, 0, 1+len(rows))
	lines = append(lines, renderHeader(scrollOff))
	for _, r := range rows {
		styled := styleLogChunk(r.chunk, r.fullLine, a.searchQuery)
		lines = append(lines, padANSI(" "+r.prefix+styled, width))
	}
	return lines
}

func (a *dashApp) renderRoutesTabLocked(width, height int) []string {
	var raw bytes.Buffer
	_ = WriteRoutes(a.routesRep, false, a.lang, &raw)
	return sliceTextLines(raw.String(), width, height, a.scrollOff)
}

func (a *dashApp) renderEnvTabLocked(width, height int) []string {
	cur := a.selectedItemLocked()
	var sb strings.Builder
	switch cur.kind {
	case itemAll:
		fmt.Fprintf(&sb, "%s: %s\n", a.lang.Text("Workspace", "工作区"), a.workspace)
		if a.manifest.GoModulePrefix != "" {
			fmt.Fprintf(&sb, "goModulePrefix: %s\n", a.manifest.GoModulePrefix)
		}
		if a.manifest.GoProxy != "" {
			fmt.Fprintf(&sb, "goProxy: %s\n", a.manifest.GoProxy)
		}
		if a.gatewayURL != "" {
			fmt.Fprintf(&sb, "Gateway: %s (discovery=%s, configMode=%s)\n", a.gatewayURL, a.manifest.Gateway.EffectiveDiscovery(), a.manifest.EffectiveGatewayConfigMode())
		}
		fmt.Fprintln(&sb, a.lang.Text("\nSelect a service or infra item on the left to inspect its config & env.", "\n在左侧选择某个服务或中间件，查看详细配置与环境变量。"))
	case itemService, itemGateway:
		info, ok := a.envCache[cur.alias]
		if !ok {
			fmt.Fprintln(&sb, a.lang.Text("Loading service environment…", "正在加载服务配置与环境变量…"))
		} else {
			fmt.Fprintf(&sb, "Alias:   %s\n", info.Alias)
			fmt.Fprintf(&sb, "WorkDir: %s\n", info.WorkDir)
			fmt.Fprintf(&sb, "Config:  %s\n", info.ConfigPath)
			fmt.Fprintf(&sb, "Args:    %s\n", strings.Join(info.Args, " "))
			if info.Listen != "" {
				fmt.Fprintf(&sb, "Listen:  %s\n", info.Listen)
			}
			fmt.Fprintln(&sb, "\nEnv:")
			keys := make([]string, 0, len(info.Env))
			for k := range info.Env {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				fmt.Fprintf(&sb, "  %s=%s\n", k, info.Env[k])
			}
		}
	case itemInfra:
		fmt.Fprintf(&sb, "Middleware: %s\n", cur.alias)
		fmt.Fprintf(&sb, "Address:    %s\n", a.infraAddrLocked(cur.alias, a.manifest, a.ports))
		for _, ot := range a.openList {
			if ot.Name == cur.uiTarget || ot.Name == cur.alias {
				fmt.Fprintf(&sb, "Web UI:     %s\n", ot.URL)
				if cred := formatTargetCred(ot); cred != "" {
					fmt.Fprintf(&sb, "Creds:      %s\n", cred)
				}
			}
		}
		if cur.alias == "postgres" || cur.alias == "mysql" || cur.alias == "redis" {
			fmt.Fprintf(&sb, "Shell:      goairix stack shell %s\n", cur.alias)
		}
	}
	return sliceTextLines(sb.String(), width, height, a.scrollOff)
}

func (a *dashApp) renderInfraTabLocked(width, height int) []string {
	var sb strings.Builder
	fmt.Fprintln(&sb, a.lang.Text("Enabled Infra & Web Consoles:", "已启用的中间件与 Web 控制台："))
	fmt.Fprintln(&sb)
	any := false
	for _, it := range a.items {
		if it.kind != itemInfra {
			continue
		}
		any = true
		state := "DOWN"
		if it.running {
			state = "UP"
		}
		addr := a.infraAddrLocked(it.alias, a.manifest, a.ports)
		fmt.Fprintf(&sb, "  %-14s [%-4s]  %s\n", it.alias, state, addr)
	}
	if !any {
		fmt.Fprintln(&sb, a.lang.Text("  (no middlewares enabled — pure static host-native mode)", "  （未启用任何中间件，当前为纯静态本机模式）"))
	}
	if len(a.openList) > 0 {
		fmt.Fprintln(&sb, a.lang.Text("\nWeb Consoles (press 'o' on selected item to open):", "\nWeb 控制台（选中对应项按 o 在浏览器打开）："))
		for _, ot := range a.openList {
			cred := formatTargetCred(ot)
			if cred != "" {
				fmt.Fprintf(&sb, "  %-10s %-26s (%s)\n", ot.Name, ot.URL, cred)
			} else {
				fmt.Fprintf(&sb, "  %-10s %s\n", ot.Name, ot.URL)
			}
		}
	}
	return sliceTextLines(sb.String(), width, height, a.scrollOff)
}

func (a *dashApp) renderHelpOverlayLocked(buf *strings.Builder, w, h int) {
	rows := []string{
		a.lang.Text("goairix stack dash — Hotkeys", "goairix stack dash — 快捷键说明"),
		"",
		a.lang.Text("  ↑/↓ or j/k / 0-9   Select service or middleware", "  ↑/↓ 或 j/k / 0-9   切换服务或中间件"),
		a.lang.Text("  Tab / ←/→          Switch right pane tab", "  Tab / ←/→          切换右侧视图标签页"),
		a.lang.Text("  l / t / e / i      Jump to Logs / Routes / Env / Infra", "  l / t / e / i      直达 日志 / 路由 / 配置 / 中间件"),
		a.lang.Text("  /                  Search logs (Enter apply, Esc clear)", "  /                  搜索日志（Enter 生效，Esc 清空）"),
		a.lang.Text("  E                  Toggle ERROR/WARN lines only", "  E                  切换仅看 ERROR/WARN 日志"),
		a.lang.Text("  PgUp/PgDn or [/]   Scroll logs (g top, G follow bottom)", "  PgUp/PgDn 或 [/]   翻页滚动日志（g 跳顶，G 回到最新）"),
		a.lang.Text("  w / < >            Toggle line wrap / horizontal scroll", "  w / < >            开关日志自动折行 / 左右水平滚动"),
		a.lang.Text("  v                  Open full raw log file in pager (less)", "  v                  用系统分页器（less）打开完整日志文件"),
		a.lang.Text("  r / R              Restart selected / Restart ALL", "  r / R              重启选中服务 / 重启全部服务"),
		a.lang.Text("  u / x              Start / Stop selected service (for IDE)", "  u / x              单独启动 / 停止选中服务（便于 IDE 调试）"),
		a.lang.Text("  o                  Open Web UI in browser", "  o                  在浏览器打开对应 Web 控制台"),
		a.lang.Text("  c                  Clear logs in current view", "  c                  清空当前视图日志"),
		a.lang.Text("  q / Ctrl+C         Quit dashboard", "  q / Ctrl+C         退出控制台"),
		"",
		a.lang.Text("  Press Esc or ? to close", "  按 Esc 或 ? 关闭"),
	}
	boxW := min(w-4, 66)
	boxH := len(rows) + 2
	startRow := max(2, (h-boxH)/2)
	startCol := max(2, (w-boxW)/2)

	writeAt := func(row, col int, s string) {
		fmt.Fprintf(buf, "\x1b[%d;%dH%s", row, col, s)
	}
	writeAt(startRow, startCol, ansiBgGray+ansiBold+ansiCyan+"┌"+strings.Repeat("─", boxW-2)+"┐"+ansiReset)
	for i, r := range rows {
		line := padDisplay(truncateDisplay(r, boxW-2), boxW-2)
		style := ansiBgGray + ansiWhite
		if i == 0 {
			style = ansiBgBlue + ansiBold + ansiWhite
		}
		writeAt(startRow+1+i, startCol, style+"│"+line+"│"+ansiReset)
	}
	writeAt(startRow+boxH-1, startCol, ansiBgGray+ansiBold+ansiCyan+"└"+strings.Repeat("─", boxW-2)+"┘"+ansiReset)
}

func sliceTextLines(text string, width, height, scrollOff int) []string {
	raw := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if scrollOff > len(raw)-height {
		scrollOff = max(0, len(raw)-height)
	}
	start := max(0, scrollOff)
	end := min(len(raw), start+height)
	out := make([]string, 0, height)
	for _, line := range raw[start:end] {
		out = append(out, " "+padDisplay(truncateDisplay(line, max(1, width-1)), max(1, width-1)))
	}
	return out
}

func isErrorOrWarnLine(s string) bool {
	u := strings.ToUpper(s)
	return strings.Contains(u, "ERROR") || strings.Contains(u, "WARN") || strings.Contains(u, "FATAL") || strings.Contains(u, "PANIC")
}

func sanitizeLogLine(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\t", "  ")
}

func styleLogChunk(chunk, fullLine, query string) string {
	if query != "" {
		lower := strings.ToLower(chunk)
		qLower := strings.ToLower(query)
		if len(lower) == len(chunk) && len(qLower) == len(query) {
			if idx := strings.Index(lower, qLower); idx >= 0 && idx+len(qLower) <= len(chunk) {
				return chunk[:idx] + ansiHlMatch + chunk[idx:idx+len(qLower)] + ansiReset + chunk[idx+len(qLower):]
			}
		}
	}
	u := strings.ToUpper(fullLine)
	switch {
	case strings.Contains(u, "ERROR") || strings.Contains(u, "FATAL") || strings.Contains(u, "PANIC"):
		return ansiRed + chunk + ansiReset
	case strings.Contains(u, "WARN"):
		return ansiYellow + chunk + ansiReset
	default:
		return chunk
	}
}

func runeDisplayWidth(r rune) int {
	if r < 32 {
		return 0
	}
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) ||
		(r >= 0xFF00 && r <= 0xFFEF) || (r >= 0x3000 && r <= 0x303F) {
		return 2
	}
	return 1
}

func displayWidth(s string) int {
	w := 0
	inEsc := false
	for _, r := range s {
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			continue
		}
		w += runeDisplayWidth(r)
	}
	return w
}

func truncateDisplay(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	var out strings.Builder
	w := 0
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if w+rw > maxW {
			break
		}
		out.WriteRune(r)
		w += rw
	}
	return out.String()
}

// wrapDisplayWithCont splits s into display-width-bounded lines without losing
// characters. The first line fits within firstW columns and continuation lines
// fit within contW columns (CJK double-width runes are respected).
func wrapDisplayWithCont(s string, firstW, contW int) []string {
	if firstW <= 0 {
		firstW = 1
	}
	if contW <= 0 {
		contW = 1
	}
	if s == "" {
		return []string{""}
	}
	var chunks []string
	var cur strings.Builder
	w := 0
	limit := firstW
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if w > 0 && w+rw > limit {
			chunks = append(chunks, cur.String())
			cur.Reset()
			w = 0
			limit = contW
		}
		cur.WriteRune(r)
		w += rw
	}
	chunks = append(chunks, cur.String())
	return chunks
}

// sliceDisplayFrom returns the visible substring starting at display column
// colOff and spanning at most maxW display columns.
func sliceDisplayFrom(s string, colOff, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if colOff < 0 {
		colOff = 0
	}
	var out strings.Builder
	col := 0
	written := 0
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if col+rw <= colOff {
			col += rw
			continue
		}
		if col < colOff && col+rw > colOff {
			// A wide rune straddles the left viewport boundary: pad 1 col.
			out.WriteByte(' ')
			written++
			col += rw
			if written >= maxW {
				break
			}
			continue
		}
		if written+rw > maxW {
			break
		}
		out.WriteRune(r)
		written += rw
		col += rw
	}
	return out.String()
}

func padDisplay(s string, width int) string {
	w := displayWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func padANSI(s string, width int) string {
	w := displayWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func parseKeyBytes(b []byte) keyEvent {
	if len(b) == 0 {
		return keyEvent{}
	}
	if b[0] == 3 {
		return keyEvent{kind: "ctrl-c"}
	}
	if b[0] == '\t' {
		return keyEvent{kind: "tab"}
	}
	if b[0] == '\r' || b[0] == '\n' {
		return keyEvent{kind: "enter"}
	}
	if b[0] == 0x7f || b[0] == 0x08 {
		return keyEvent{kind: "backspace"}
	}
	if b[0] == 0x1b {
		if len(b) == 1 {
			return keyEvent{kind: "esc"}
		}
		if len(b) >= 3 && b[1] == '[' {
			switch b[2] {
			case 'A':
				return keyEvent{kind: "up"}
			case 'B':
				return keyEvent{kind: "down"}
			case 'C':
				return keyEvent{kind: "right"}
			case 'D':
				return keyEvent{kind: "left"}
			case 'H':
				return keyEvent{kind: "home"}
			case 'F':
				return keyEvent{kind: "end"}
			case '5':
				return keyEvent{kind: "pgup"}
			case '6':
				return keyEvent{kind: "pgdn"}
			}
		}
		return keyEvent{kind: "esc"}
	}
	r, _ := utf8.DecodeRune(b)
	return keyEvent{kind: "char", r: r}
}

func (a *dashApp) runLoop(ctx context.Context, in io.Reader, tailLines int, extraLoop func(context.Context)) error {
	dashCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var oldState *term.State
	enterAltScreen := func() {
		a.drawMu.Lock()
		defer a.drawMu.Unlock()
		if !a.hasTTY {
			return
		}
		if st, err := term.MakeRaw(a.termFD); err == nil {
			oldState = st
			_, _ = io.WriteString(a.out, "\x1b[?1049h\x1b[?25l")
		}
	}
	exitAltScreen := func() {
		a.drawMu.Lock()
		defer a.drawMu.Unlock()
		if !a.hasTTY || oldState == nil {
			return
		}
		_, _ = io.WriteString(a.out, "\x1b[?25h\x1b[?1049l")
		_ = term.Restore(a.termFD, oldState)
		oldState = nil
	}
	enterAltScreen()
	defer exitAltScreen()

	a.refreshSize()
	a.refreshStatus()

	// Listen for window resize (SIGWINCH on Unix).
	resizeCh := make(chan os.Signal, 1)
	stopResize := notifyWindowResize(resizeCh)
	defer stopResize()

	logWG := a.startLogTailers(dashCtx, tailLines)
	defer logWG.Wait()

	var extraWG sync.WaitGroup
	if extraLoop != nil {
		extraWG.Add(1)
		go func() {
			defer extraWG.Done()
			extraLoop(dashCtx)
		}()
	}
	defer extraWG.Wait()

	// Background status & clock refresh.
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-dashCtx.Done():
				return
			case <-resizeCh:
				a.refreshSize()
			case <-ticker.C:
				a.refreshStatus()
			}
		}
	}()

	// Render loop (coalesced redraws).
	renderDone := make(chan struct{})
	go func() {
		defer close(renderDone)
		draw := func() {
			if !a.hasTTY || a.renderPaused.Load() {
				return
			}
			frame := a.renderFrame()
			a.drawMu.Lock()
			if !a.renderPaused.Load() {
				_, _ = io.WriteString(a.out, frame)
			}
			a.drawMu.Unlock()
		}
		draw()
		for {
			select {
			case <-dashCtx.Done():
				return
			case <-a.dirtyCh:
				draw()
			}
		}
	}()
	defer func() {
		cancel()
		<-renderDone
	}()

	for {
		keyCtx, cancelKey := context.WithCancel(dashCtx)
		_ = a.readKeyLoop(keyCtx, cancelKey, in)
		cancelKey()

		a.mu.Lock()
		pager := a.pagerPath
		a.pagerPath = ""
		a.mu.Unlock()
		if pager == "" {
			cancel()
			return nil
		}

		// Temporarily suspend TUI to open the full raw log file in $PAGER / less.
		a.renderPaused.Store(true)
		exitAltScreen()
		pagerErr := runLogPager(ctx, pager)
		enterAltScreen()
		a.renderPaused.Store(false)
		a.refreshSize()
		if pagerErr != nil {
			a.setToast(fmt.Sprintf(a.lang.Text("Pager exited with error: %v", "分页器退出异常：%v"), pagerErr), true)
		}
		a.markDirty()
	}
}

func runLogPager(ctx context.Context, logPath string) error {
	var bin string
	var args []string
	if envPager := strings.Fields(os.Getenv("PAGER")); len(envPager) > 0 {
		bin = envPager[0]
		args = append(args, envPager[1:]...)
		if filepath.Base(bin) == "less" {
			hasR := slices.Contains(args, "-R")
			if !hasR {
				args = append(args, "-R")
			}
		}
		args = append(args, logPath)
	} else if path, err := exec.LookPath("less"); err == nil {
		bin = path
		args = []string{"-R", "+G", logPath}
	} else if path, err := exec.LookPath("more"); err == nil {
		bin = path
		args = []string{logPath}
	} else {
		return fmt.Errorf("no pager (less/more) found in PATH; set $PAGER or inspect %s directly", logPath)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (a *dashApp) readKeyLoop(ctx context.Context, cancel context.CancelFunc, in io.Reader) error {
	if in == nil {
		<-ctx.Done()
		return nil
	}
	cr, err := cancelreader.NewReader(in)
	if err != nil {
		buf := make([]byte, 16)
		for {
			if ctx.Err() != nil {
				return nil
			}
			n, rerr := in.Read(buf)
			if n > 0 && a.handleEvent(ctx, parseKeyBytes(buf[:n])) {
				cancel()
				return nil
			}
			if rerr != nil {
				<-ctx.Done()
				return nil
			}
		}
	}
	defer func() { _ = cr.Close() }()
	go func() {
		<-ctx.Done()
		cr.Cancel()
	}()
	buf := make([]byte, 16)
	for {
		n, rerr := cr.Read(buf)
		if n > 0 && a.handleEvent(ctx, parseKeyBytes(buf[:n])) {
			cancel()
			return nil
		}
		if rerr != nil {
			return nil
		}
	}
}

// RunDashboard launches the full-screen split-pane TUI attached to a workspace.
// Exiting the dashboard detaches cleanly without stopping background services.
func RunDashboard(ctx context.Context, root string, opts DashOptions, lang locale.Language, in io.Reader, out io.Writer) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	m, err := Load(root)
	if err != nil {
		return err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return err
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		return err
	}
	termFD := 0
	hasTTY := false
	if opts.TTY {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			termFD = int(f.Fd())
			hasTTY = true
		}
	}
	app := newDashApp(root, m, plan, ports, opts.Targets, lang, out, termFD, hasTTY, opts.WatchMode)
	if len(app.items) <= 1 {
		return locale.Errorf("no services, gateway, or middlewares configured in workspace", "工作区中没有已配置的服务、网关或中间件")
	}
	if !hasTTY {
		// Non-interactive fallback: print status & routes cleanly and exit.
		if err := Status(ctx, root, lang, out); err != nil {
			return err
		}
		if err := WriteRoutes(app.routesRep, false, lang, out); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, lang.Text(
			"\nTip: non-interactive terminal detected; use `goairix stack context --json` or `goairix stack logs <target> --tail 100` for automated inspection.",
			"\n提示：当前为非交互终端；自动化脚本或 AI Agent 请改用 `goairix stack context --json` 或 `goairix stack logs <目标> --tail 100`。",
		))
		return err
	}
	return app.runLoop(ctx, in, opts.Tail, nil)
}
