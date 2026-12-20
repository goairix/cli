package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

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
	Existing           []string
	Defaults           []string
	AllowEmptyFallback bool
}

// componentPickerState wraps multiPickerState for component selection with catalog dependency validation.
type componentPickerState struct {
	*multiPickerState
	options  []componentOption
	existing []string
	catalog  scaffold.Catalog
}

func newComponentPickerState(catalog scaffold.Catalog, opts componentPickerOptions) *componentPickerState {
	options := orderedComponentOptions(catalog, opts.Existing)
	items := make([]pickerItem, len(options))
	for i, opt := range options {
		items[i] = pickerItem{Value: opt.Name, Label: opt.Name, DescEn: opt.En, DescZh: opt.Zh}
	}
	existing := slices.Clone(opts.Existing)
	validate := func(picked []string) ([]string, error) {
		if len(picked) == 0 {
			return nil, locale.Errorf("select at least one component", "请至少选择一个组件")
		}
		resolved, err := catalog.Resolve(existing, picked)
		if err != nil {
			return nil, err
		}
		if len(existing) > 0 {
			return picked, nil
		}
		return resolved, nil
	}
	mp := newMultiPickerState("Select components", "请选择组件", items, slices.Clone(opts.Defaults), validate)
	return &componentPickerState{
		multiPickerState: mp,
		options:          options,
		existing:         existing,
		catalog:          catalog,
	}
}

func (s *componentPickerState) selectedNames() []string {
	return s.selectedValues()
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
		return runMultiSelectTUI(ctx, lang, "Selected components", "已选组件", state.multiPickerState, inFile, outFile)
	}
	return runComponentLinePicker(ctx, lang, state, opts, in, out, readLine)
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
