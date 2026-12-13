package stack

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
)

// DashOptions configures the interactive workspace console (goairix stack dash / stack up --watch).
type DashOptions struct {
	Targets []string // optional subset of aliases to follow
	Tail    int      // initial trailing lines per log file (default 20)
	TTY     bool
}

var ansiPalette = []string{
	"\x1b[36m", // cyan
	"\x1b[32m", // green
	"\x1b[33m", // yellow
	"\x1b[35m", // magenta
	"\x1b[34m", // blue
	"\x1b[96m", // bright cyan
	"\x1b[92m", // bright green
	"\x1b[93m", // bright yellow
}

const ansiReset = "\x1b[0m"

// crlfWriter translates lone '\n' into "\r\n" while a terminal is in raw mode.
type crlfWriter struct {
	w io.Writer
}

func (c crlfWriter) Write(p []byte) (int, error) {
	if !bytes.ContainsRune(p, '\n') {
		return c.w.Write(p)
	}
	var buf bytes.Buffer
	buf.Grow(len(p) + 16)
	for i := range p {
		if p[i] == '\n' && (i == 0 || p[i-1] != '\r') {
			buf.WriteByte('\r')
		}
		buf.WriteByte(p[i])
	}
	if _, err := c.w.Write(buf.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

type dashController struct {
	root       string
	targets    []string
	lang       locale.Language
	out        io.Writer
	useColor   bool
	mu         sync.RWMutex
	filter     string // "" means all
	filterIdx  int    // 0 = all, 1..len(targets) = targets[i-1]
	restartFn  func(ctx context.Context, alias string) error
	statusFn   func(ctx context.Context) error
	routesFn   func() error
}

func newDashController(root string, targets []string, lang locale.Language, out io.Writer, useColor bool) *dashController {
	d := &dashController{
		root:     root,
		targets:  slices.Clone(targets),
		lang:     lang,
		out:      out,
		useColor: useColor,
	}
	d.restartFn = func(ctx context.Context, alias string) error {
		return Restart(ctx, d.root, alias, d.lang, d.out)
	}
	d.statusFn = func(ctx context.Context) error {
		return Status(ctx, d.root, d.lang, d.out)
	}
	d.routesFn = func() error {
		rep, err := InspectRoutes(d.root)
		if err != nil {
			return err
		}
		return WriteRoutes(rep, false, d.lang, d.out)
	}
	return d
}

func (d *dashController) currentFilter() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.filter
}

func (d *dashController) shouldDisplay(alias string) bool {
	f := d.currentFilter()
	return f == "" || f == alias
}

func (d *dashController) formatPrefix(alias string, idx int) string {
	if !d.useColor {
		return "[" + alias + "] "
	}
	color := ansiPalette[idx%len(ansiPalette)]
	return color + "[" + alias + "]" + ansiReset + " "
}

func (d *dashController) writeHelp() {
	filterLabel := d.currentFilter()
	if filterLabel == "" {
		filterLabel = d.lang.Text("all", "全部")
	}
	_, _ = fmt.Fprintf(d.out,
		d.lang.Text(
			"\n[dash] Filter: %s | Keys: [s] status  [t] routes  [f] cycle filter  [1-9] pick service  [r] restart  [c] clear  [h] help  [q] quit\n",
			"\n[控制台] 当前过滤：%s | 快捷键：[s] 状态  [t] 路由  [f] 切换服务过滤  [1-9] 指定服务  [r] 重启  [c] 清屏  [h] 帮助  [q] 退出\n",
		),
		filterLabel,
	)
	if len(d.targets) > 0 {
		var numbered []string
		for i, name := range d.targets {
			if i >= 9 {
				break
			}
			numbered = append(numbered, fmt.Sprintf("%d:%s", i+1, name))
		}
		_, _ = fmt.Fprintf(d.out, d.lang.Text("[dash] Services: %s\n", "[控制台] 服务列表：%s\n"), strings.Join(numbered, "  "))
	}
}

// handleKey processes one control keystroke and returns true when the user requested quit.
func (d *dashController) handleKey(ctx context.Context, b byte) bool {
	switch b {
	case 'q', 'Q', 3: // q or Ctrl+C
		return true
	case 'h', 'H', '?':
		d.writeHelp()
	case 'c', 'C':
		_, _ = io.WriteString(d.out, "\x1b[2J\x1b[H")
		d.writeHelp()
	case 's', 'S':
		_, _ = fmt.Fprintln(d.out)
		if err := d.statusFn(ctx); err != nil {
			_, _ = fmt.Fprintf(d.out, "[dash] status error: %v\n", err)
		}
	case 't', 'T':
		_, _ = fmt.Fprintln(d.out)
		if err := d.routesFn(); err != nil {
			_, _ = fmt.Fprintf(d.out, "[dash] routes error: %v\n", err)
		}
	case 'f', 'F':
		d.mu.Lock()
		if len(d.targets) > 0 {
			d.filterIdx = (d.filterIdx + 1) % (len(d.targets) + 1)
			if d.filterIdx == 0 {
				d.filter = ""
			} else {
				d.filter = d.targets[d.filterIdx-1]
			}
		}
		cur := d.filter
		d.mu.Unlock()
		if cur == "" {
			_, _ = fmt.Fprintln(d.out, d.lang.Text("[dash] Log filter: all services", "[控制台] 日志过滤：全部服务"))
		} else {
			_, _ = fmt.Fprintf(d.out, d.lang.Text("[dash] Log filter: %s\n", "[控制台] 日志过滤：仅显示 %s\n"), cur)
		}
	case '0':
		d.mu.Lock()
		d.filterIdx = 0
		d.filter = ""
		d.mu.Unlock()
		_, _ = fmt.Fprintln(d.out, d.lang.Text("[dash] Log filter: all services", "[控制台] 日志过滤：全部服务"))
	case 'r', 'R':
		target := d.currentFilter()
		var toRestart []string
		if target != "" {
			toRestart = []string{target}
		} else {
			toRestart = slices.Clone(d.targets)
		}
		for _, alias := range toRestart {
			_, _ = fmt.Fprintf(d.out, d.lang.Text("[dash] Restarting %s…\n", "[控制台] 正在重启 %s…\n"), alias)
			if err := d.restartFn(ctx, alias); err != nil {
				_, _ = fmt.Fprintf(d.out, d.lang.Text("[dash] Restart failed for %s: %v\n", "[控制台] %s 重启失败：%v\n"), alias, err)
			}
		}
	default:
		if b >= '1' && b <= '9' {
			idx := int(b - '1')
			d.mu.Lock()
			if idx < len(d.targets) {
				d.filterIdx = idx + 1
				d.filter = d.targets[idx]
				cur := d.filter
				d.mu.Unlock()
				_, _ = fmt.Fprintf(d.out, d.lang.Text("[dash] Log filter: %s\n", "[控制台] 日志过滤：仅显示 %s\n"), cur)
			} else {
				d.mu.Unlock()
			}
		}
	}
	return false
}

// startLogTailers tails .goairix/logs/<alias>.log for each target in the background until ctx is cancelled.
func (d *dashController) startLogTailers(ctx context.Context, tailLines int) *sync.WaitGroup {
	if tailLines <= 0 {
		tailLines = 20
	}
	var wg sync.WaitGroup
	for idx, alias := range d.targets {
		logPath := filepath.Join(d.root, ".goairix", "logs", alias+".log")
		prefix := d.formatPrefix(alias, idx)
		wg.Add(1)
		go func(alias, logPath, prefix string) {
			defer wg.Done()
			d.tailOneLog(ctx, alias, logPath, prefix, tailLines)
		}(alias, logPath, prefix)
	}
	return &wg
}

func (d *dashController) tailOneLog(ctx context.Context, alias, logPath, prefix string, tailLines int) {
	var offset int64
	initialized := false
	ticker := time.NewTicker(250 * time.Millisecond)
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
			lines := readLastLines(f, tailLines)
			for _, line := range lines {
				if d.shouldDisplay(alias) {
					_, _ = fmt.Fprintf(d.out, "%s%s\n", prefix, line)
				}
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
			if d.shouldDisplay(alias) {
				_, _ = fmt.Fprintf(d.out, "%s%s\n", prefix, sc.Text())
			}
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

// RunDashboard opens an interactive terminal console attached to a running workspace.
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
	targets := resolveDashTargets(m, plan, opts.Targets)
	if len(targets) == 0 {
		return locale.Errorf("no services or gateway configured in workspace", "工作区中没有已配置的服务或托管网关")
	}

	var outMu sync.Mutex
	w := io.Writer(&lockedWriter{w: out, mu: &outMu})
	restore := func() {}
	useColor := opts.TTY

	if opts.TTY {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			if oldState, err := term.MakeRaw(int(f.Fd())); err == nil {
				w = &lockedWriter{w: crlfWriter{w: out}, mu: &outMu}
				restore = func() { _ = term.Restore(int(f.Fd()), oldState) }
			}
		}
	}
	defer restore()

	dashCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ctrl := newDashController(root, targets, lang, w, useColor)
	_ = Status(dashCtx, root, lang, w)
	ctrl.writeHelp()

	wg := ctrl.startLogTailers(dashCtx, opts.Tail)
	defer wg.Wait()

	return ctrl.readKeysLoop(dashCtx, cancel, in)
}

func resolveDashTargets(m Manifest, plan WorkspacePlan, filter []string) []string {
	var all []string
	for _, s := range plan.Services {
		all = append(all, s.Alias)
	}
	if m.GatewayEnabled() {
		all = append(all, "gateway")
	}
	if len(filter) == 0 {
		return all
	}
	var selected []string
	for _, name := range filter {
		if slices.Contains(all, name) && !slices.Contains(selected, name) {
			selected = append(selected, name)
		}
	}
	return selected
}

func (d *dashController) readKeysLoop(ctx context.Context, cancel context.CancelFunc, in io.Reader) error {
	if in == nil {
		<-ctx.Done()
		return nil
	}
	cr, err := cancelreader.NewReader(in)
	if err != nil {
		// Fallback for non-cancellable readers (e.g. bytes.Reader in unit tests).
		buf := make([]byte, 1)
		for {
			if ctx.Err() != nil {
				return nil
			}
			n, rerr := in.Read(buf)
			if n > 0 && d.handleKey(ctx, buf[0]) {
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
	buf := make([]byte, 1)
	for {
		n, rerr := cr.Read(buf)
		if n > 0 && d.handleKey(ctx, buf[0]) {
			cancel()
			return nil
		}
		if rerr != nil {
			return nil
		}
	}
}
