package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

type componentOption struct {
	Name string
	En   string
	Zh   string
}

var curatedComponentMeta = []componentOption{
	{Name: "http", En: "HTTP server (Gin routing & validation)", Zh: "HTTP 服务（Gin 路由与参数校验）"},
	{Name: "health", En: "Health check endpoints (/healthz, /readyz)", Zh: "健康检查端点（/healthz、/readyz）"},
	{Name: "grpc-server", En: "gRPC server (with api/ Proto contracts)", Zh: "gRPC 服务端（含 api/ Proto 契约与生成）"},
	{Name: "grpc-client", En: "gRPC client & connection pool", Zh: "gRPC 客户端与连接池"},
	{Name: "websocket", En: "WebSocket real-time server", Zh: "WebSocket 实时通信服务"},
	{Name: "database", En: "SQL database (GORM, Postgres/MySQL & migrations)", Zh: "关系型数据库（GORM，Postgres / MySQL 与迁移）"},
	{Name: "redis", En: "Redis cache & distributed store", Zh: "Redis 缓存与分布式能力"},
	{Name: "mq", En: "Message queue (RabbitMQ / memory adapter)", Zh: "消息队列（RabbitMQ / 内存适配器）"},
	{Name: "storage", En: "Object storage (local / MinIO / S3 / OSS / COS / OBS)", Zh: "对象存储（本地 / MinIO / S3 / OSS / COS / OBS）"},
	{Name: "registry", En: "Service registry & discovery (etcd, requires gRPC)", Zh: "服务注册与发现（etcd，需配合 gRPC）"},
	{Name: "config-center", En: "Config center (etcd dynamic reload)", Zh: "配置中心（etcd 动态加载与热更新）"},
	{Name: "gateway", En: "Gateway route auto-registration (requires http)", Zh: "网关路由自动注册（依赖 http）"},
	{Name: "observability", En: "Observability (OpenTelemetry Trace / Metrics / Log)", Zh: "可观测性（OpenTelemetry Trace / Metrics / Log）"},
}

func orderedComponentOptions(catalog scaffold.Catalog, exclude []string) []componentOption {
	excluded := make(map[string]bool, len(exclude))
	for _, name := range exclude {
		excluded[name] = true
	}
	seen := make(map[string]bool, len(catalog.Components))
	options := make([]componentOption, 0, len(catalog.Components))
	for _, meta := range curatedComponentMeta {
		if _, ok := catalog.Components[meta.Name]; ok && !excluded[meta.Name] {
			options = append(options, meta)
			seen[meta.Name] = true
		}
	}
	// Include any future components added to manifest.json that aren't in curatedComponentMeta yet.
	extras := slices.Collect(maps.Keys(catalog.Components))
	slices.Sort(extras)
	for _, name := range extras {
		if !seen[name] && !excluded[name] {
			options = append(options, componentOption{Name: name})
		}
	}
	return options
}

type componentPickerOptions struct {
	Existing           []string // already installed components (for `goairix add`)
	Defaults           []string // pre-checked components (e.g. ["http", "health"] for `new`)
	AllowEmptyFallback bool     // empty input in line mode falls back to defaultComponents
}

// componentPickerState holds the interactive checkbox selector state for pure unit testing.
type componentPickerState struct {
	options  []componentOption
	defaults []string
	existing []string
	catalog  scaffold.Catalog
	cursor   int
	selected map[string]bool
	errMsg   string
}

func newComponentPickerState(catalog scaffold.Catalog, opts componentPickerOptions) *componentPickerState {
	options := orderedComponentOptions(catalog, opts.Existing)
	sel := make(map[string]bool, len(opts.Defaults))
	for _, name := range opts.Defaults {
		sel[name] = true
	}
	return &componentPickerState{
		options:  options,
		defaults: slices.Clone(opts.Defaults),
		existing: slices.Clone(opts.Existing),
		catalog:  catalog,
		selected: sel,
	}
}

func (s *componentPickerState) moveUp() {
	if len(s.options) == 0 {
		return
	}
	s.cursor = (s.cursor - 1 + len(s.options)) % len(s.options)
	s.errMsg = ""
}

func (s *componentPickerState) moveDown() {
	if len(s.options) == 0 {
		return
	}
	s.cursor = (s.cursor + 1) % len(s.options)
	s.errMsg = ""
}

func (s *componentPickerState) toggleCurrent() {
	if len(s.options) == 0 {
		return
	}
	name := s.options[s.cursor].Name
	if s.selected[name] {
		delete(s.selected, name)
	} else {
		s.selected[name] = true
	}
	s.errMsg = ""
}

func (s *componentPickerState) toggleAll() {
	allSelected := len(s.options) > 0 && len(s.selected) == len(s.options)
	clear(s.selected)
	if !allSelected {
		for _, opt := range s.options {
			s.selected[opt.Name] = true
		}
	} else {
		for _, name := range s.defaults {
			s.selected[name] = true
		}
	}
	s.errMsg = ""
}

func (s *componentPickerState) selectedNames() []string {
	var out []string
	for _, opt := range s.options {
		if s.selected[opt.Name] {
			out = append(out, opt.Name)
		}
	}
	return out
}

func (s *componentPickerState) confirm(lang locale.Language) ([]string, bool) {
	picked := s.selectedNames()
	if len(picked) == 0 {
		s.errMsg = lang.Text("select at least one component", "请至少选择一个组件")
		return nil, false
	}
	resolved, err := s.catalog.Resolve(s.existing, picked)
	if err != nil {
		s.errMsg = lang.Localize(err).Error()
		return nil, false
	}
	// When adding to an existing project, return the newly requested components (Resolve includes existing).
	if len(s.existing) > 0 {
		return picked, true
	}
	return resolved, true
}

func (s *componentPickerState) renderLines(lang locale.Language, width int) []string {
	var lines []string
	header := lang.Text(
		"Select components (↑/↓ move, Space toggle, a all/reset, Enter confirm, Ctrl+C cancel):",
		"请选择组件（↑/↓ 移动，空格 勾选/取消，a 全选/重置，回车 确认，Ctrl+C 取消）：",
	)
	lines = append(lines, truncateColumns(header, width))
	for i, opt := range s.options {
		pointer := "  "
		if i == s.cursor {
			pointer = "> "
		}
		box := "[ ]"
		if s.selected[opt.Name] {
			box = "[x]"
		}
		desc := lang.Text(opt.En, opt.Zh)
		var row string
		if desc != "" {
			row = fmt.Sprintf("%s%s %-14s %s", pointer, box, opt.Name, desc)
		} else {
			row = fmt.Sprintf("%s%s %s", pointer, box, opt.Name)
		}
		lines = append(lines, truncateColumns(row, width))
	}
	picked := s.selectedNames()
	var summary string
	if len(picked) == 0 {
		summary = lang.Text("Selected: (none)", "当前已选：（无）")
	} else {
		summary = fmt.Sprintf(lang.Text("Selected (%d): %s", "当前已选（%d 项）：%s"), len(picked), strings.Join(picked, ", "))
	}
	lines = append(lines, truncateColumns(summary, width))
	if s.errMsg != "" {
		lines = append(lines, truncateColumns("! "+s.errMsg, width))
	}
	return lines
}

// truncateColumns truncates s so its terminal display width does not exceed maxCols (CJK runes count as 2 columns).
func truncateColumns(s string, maxCols int) string {
	if maxCols <= 0 {
		return s
	}
	cols := 0
	var b strings.Builder
	for _, r := range s {
		w := runeDisplayWidth(r)
		if cols+w > maxCols {
			if maxCols >= 1 {
				b.WriteRune('…')
			}
			break
		}
		b.WriteRune(r)
		cols += w
	}
	return b.String()
}

func runeDisplayWidth(r rune) int {
	if r < 0x80 {
		return 1
	}
	// Common CJK / fullwidth Unicode blocks rendered as 2 columns in monospace terminals.
	if (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) {
		return 2
	}
	return 1
}

// parseComponentSelectionText parses comma- or space-separated numbers (1-based), names, or presets (base/full/grpc).
func parseComponentSelectionText(raw string, options []componentOption, allowEmptyFallback bool) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowEmptyFallback {
			return newComponents(defaultComponents), nil
		}
		return nil, locale.Errorf("select at least one component", "请至少选择一个组件")
	}
	// Allow comma, Chinese comma, or whitespace separators.
	normalized := strings.ReplaceAll(trimmed, "，", ",")
	fields := strings.FieldsFunc(normalized, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	var result []string
	for _, tok := range fields {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if n, err := strconv.Atoi(tok); err == nil {
			if n < 1 || n > len(options) {
				return nil, locale.Errorf("component number %d out of range (1-%d)", "组件编号 %d 超出范围（1-%d）", n, len(options))
			}
			result = append(result, options[n-1].Name)
			continue
		}
		if tok == defaultComponents {
			result = append(result, "http", "health")
			continue
		}
		result = append(result, tok)
	}
	if len(result) == 0 {
		if allowEmptyFallback {
			return newComponents(defaultComponents), nil
		}
		return nil, locale.Errorf("select at least one component", "请至少选择一个组件")
	}
	return result, nil
}

func isRealInteractiveTTY(in io.Reader, out io.Writer) (*os.File, *os.File, bool) {
	inFile, okIn := in.(*os.File)
	outFile, okOut := out.(*os.File)
	if !okIn || !okOut {
		return nil, nil, false
	}
	if !term.IsTerminal(int(inFile.Fd())) || !term.IsTerminal(int(outFile.Fd())) {
		return nil, nil, false
	}
	return inFile, outFile, true
}

// selectComponentsInteractive presents an interactive checkbox TUI when both stdin and stdout are
// real terminals, and falls back to a numbered + described line prompt (supporting numbers, names,
// and presets) for piped/redirected/test inputs.
func selectComponentsInteractive(
	ctx context.Context,
	lang locale.Language,
	catalog scaffold.Catalog,
	opts componentPickerOptions,
	in io.Reader,
	out io.Writer,
	readLine func(string) (string, error),
) ([]string, error) {
	state := newComponentPickerState(catalog, opts)
	if len(state.options) == 0 {
		return nil, nil
	}
	if inFile, outFile, ok := isRealInteractiveTTY(in, out); ok {
		return runComponentCheckboxTUI(ctx, lang, state, inFile, outFile)
	}
	return runComponentLinePicker(ctx, lang, state, opts, in, out, readLine)
}

func runComponentCheckboxTUI(
	ctx context.Context,
	lang locale.Language,
	state *componentPickerState,
	inFile *os.File,
	outFile *os.File,
) (selected []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, lang.Localize(err)
	}
	fd := int(inFile.Fd())
	origState, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, term.Restore(fd, origState)) }()

	reader, err := cancelreader.NewReader(inFile)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		reader.Cancel()
		close(done)
	})
	defer func() {
		if !stop() {
			<-done
		}
		err = errors.Join(err, reader.Close())
	}()

	// Hide cursor while rendering the interactive list; always restore before returning.
	_, _ = io.WriteString(outFile, "\x1b[?25l")
	defer func() { _, _ = io.WriteString(outFile, "\x1b[?25h") }()

	prevLines := 0
	redraw := func() {
		width := 80
		if w, _, werr := term.GetSize(int(outFile.Fd())); werr == nil && w > 20 {
			width = w - 1
		}
		lines := state.renderLines(lang, width)
		var buf bytes.Buffer
		if prevLines > 0 {
			fmt.Fprintf(&buf, "\r\x1b[%dA\x1b[J", prevLines)
		}
		for i, line := range lines {
			if i == state.cursor+1 {
				// Highlight the focused row subtly with cyan/bold.
				buf.WriteString("\x1b[1;36m")
				buf.WriteString(line)
				buf.WriteString("\x1b[0m")
			} else if strings.HasPrefix(line, "! ") {
				buf.WriteString("\x1b[33m")
				buf.WriteString(line)
				buf.WriteString("\x1b[0m")
			} else {
				buf.WriteString(line)
			}
			buf.WriteString("\r\n")
		}
		_, _ = outFile.Write(buf.Bytes())
		prevLines = len(lines)
	}
	clearPicker := func() {
		if prevLines > 0 {
			_, _ = fmt.Fprintf(outFile, "\r\x1b[%dA\x1b[J", prevLines)
			prevLines = 0
		}
	}

	redraw()
	var buf [32]byte
	for {
		n, rerr := reader.Read(buf[:])
		if ctx.Err() != nil {
			clearPicker()
			return nil, lang.Localize(ctx.Err())
		}
		if rerr != nil {
			clearPicker()
			if errors.Is(rerr, io.EOF) {
				return nil, lang.Localize(context.Canceled)
			}
			return nil, rerr
		}
		data := buf[:n]
		for len(data) > 0 {
			switch data[0] {
			case 0x03, 0x04: // Ctrl+C / Ctrl+D
				clearPicker()
				return nil, lang.Localize(context.Canceled)
			case '\r', '\n':
				if picked, ok := state.confirm(lang); ok {
					clearPicker()
					_, _ = fmt.Fprintf(outFile, lang.Text("Selected components: %s\r\n", "已选组件：%s\r\n"), strings.Join(picked, ", "))
					return picked, nil
				}
				data = data[1:]
			case ' ':
				state.toggleCurrent()
				data = data[1:]
			case 'a', 'A':
				state.toggleAll()
				data = data[1:]
			case 'k', 'K':
				state.moveUp()
				data = data[1:]
			case 'j', 'J':
				state.moveDown()
				data = data[1:]
			case 'q', 'Q':
				clearPicker()
				return nil, lang.Localize(context.Canceled)
			case 0x1b: // ESC or CSI arrow sequence
				if len(data) >= 3 && (data[1] == '[' || data[1] == 'O') {
					switch data[2] {
					case 'A':
						state.moveUp()
					case 'B':
						state.moveDown()
					}
					data = data[3:]
				} else if len(data) == 1 {
					clearPicker()
					return nil, lang.Localize(context.Canceled)
				} else {
					data = data[1:]
				}
			default:
				_, size := utf8.DecodeRune(data)
				if size <= 0 {
					size = 1
				}
				data = data[size:]
			}
		}
		redraw()
	}
}

func runComponentLinePicker(
	ctx context.Context,
	lang locale.Language,
	state *componentPickerState,
	opts componentPickerOptions,
	in io.Reader,
	out io.Writer,
	readLine func(string) (string, error),
) ([]string, error) {
	// Keep redirected stdout clean (e.g. `goairix new demo --dry-run | ...`), matching prompt.go.
	display := out
	redirectedTTY := false
	if inFile, ok := in.(*os.File); ok && term.IsTerminal(int(inFile.Fd())) {
		if outFile, okOut := out.(*os.File); !okOut || !term.IsTerminal(int(outFile.Fd())) {
			display = os.Stderr
			redirectedTTY = true
		}
	}

	if !redirectedTTY {
		if opts.AllowEmptyFallback {
			_, _ = fmt.Fprintln(display, lang.Text(
				"Available components (default base = http, health; presets: full, grpc):",
				"可选组件（默认 base = http, health；预设：full = 全量，grpc = grpc-client + grpc-server）：",
			))
		} else {
			_, _ = fmt.Fprintln(display, lang.Text("Available components to add:", "可追加的组件："))
		}
		for i, opt := range state.options {
			desc := lang.Text(opt.En, opt.Zh)
			if desc != "" {
				_, _ = fmt.Fprintf(display, "  %2d) %-14s %s\n", i+1, opt.Name, desc)
			} else {
				_, _ = fmt.Fprintf(display, "  %2d) %s\n", i+1, opt.Name)
			}
		}
	}

	var question string
	if redirectedTTY {
		names := make([]string, len(state.options))
		for i, opt := range state.options {
			names[i] = opt.Name
		}
		avail := strings.Join(names, ", ")
		if opts.AllowEmptyFallback {
			question = fmt.Sprintf(lang.Text("Components (%s) [%s]: ", "可选组件（%s）[%s]："), avail, defaultComponents)
		} else {
			question = fmt.Sprintf(lang.Text("Components to add (%s): ", "可追加组件（%s）："), avail)
		}
	} else if opts.AllowEmptyFallback {
		if lang == locale.Chinese {
			question = fmt.Sprintf("选择组件（编号或名称，逗号分隔；回车默认 %s）[%s]：", defaultComponents, defaultComponents)
		} else {
			question = fmt.Sprintf("Components (numbers or names, comma-separated) [%s]: ", defaultComponents)
		}
	} else {
		question = lang.Text(
			"Components to add (numbers or names, comma-separated): ",
			"输入要追加的组件（编号或名称，逗号分隔）：",
		)
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, lang.Localize(err)
		}
		line, err := readLine(question)
		if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
			return nil, err
		}
		picked, parseErr := parseComponentSelectionText(line, state.options, opts.AllowEmptyFallback)
		if parseErr != nil {
			if errors.Is(err, io.EOF) {
				return nil, lang.Localize(parseErr)
			}
			_, _ = fmt.Fprintln(display, lang.Localize(parseErr).Error())
			continue
		}
		resolved, resolveErr := state.catalog.Resolve(opts.Existing, picked)
		if resolveErr != nil {
			if errors.Is(err, io.EOF) {
				return nil, lang.Localize(resolveErr)
			}
			_, _ = fmt.Fprintln(display, lang.Localize(resolveErr).Error())
			continue
		}
		if len(opts.Existing) > 0 {
			return picked, nil
		}
		return resolved, nil
	}
}
