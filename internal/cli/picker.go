package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/muesli/cancelreader"
	"golang.org/x/term"

	"github.com/goairix/cli/internal/locale"
)

// pickerItem represents one selectable choice in an interactive single- or multi-select prompt.
type pickerItem struct {
	Value  string
	Label  string // display name (defaults to Value if empty)
	DescEn string
	DescZh string
}

func (it pickerItem) displayLabel() string {
	if it.Label != "" {
		return it.Label
	}
	return it.Value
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

// singlePickerState holds the state of an inline single-select TUI list.
type singlePickerState struct {
	titleEn string
	titleZh string
	items   []pickerItem
	cursor  int
}

func newSinglePickerState(titleEn, titleZh string, items []pickerItem, defaultIdx int) *singlePickerState {
	if defaultIdx < 0 || defaultIdx >= len(items) {
		defaultIdx = 0
	}
	return &singlePickerState{
		titleEn: titleEn,
		titleZh: titleZh,
		items:   items,
		cursor:  defaultIdx,
	}
}

func (s *singlePickerState) moveUp() {
	if len(s.items) == 0 {
		return
	}
	s.cursor = (s.cursor - 1 + len(s.items)) % len(s.items)
}

func (s *singlePickerState) moveDown() {
	if len(s.items) == 0 {
		return
	}
	s.cursor = (s.cursor + 1) % len(s.items)
}

func (s *singlePickerState) current() pickerItem {
	return s.items[s.cursor]
}

func (s *singlePickerState) renderLines(lang locale.Language, width int) []string {
	labelWidth := 0
	for _, it := range s.items {
		if l := len(it.displayLabel()); l > labelWidth && l <= 24 {
			labelWidth = l
		}
	}
	if labelWidth < 10 {
		labelWidth = 10
	}
	header := fmt.Sprintf(
		lang.Text("%s (↑/↓ move, Enter confirm, Ctrl+C cancel):", "%s（↑/↓ 移动，回车 确认，Ctrl+C 取消）："),
		lang.Text(s.titleEn, s.titleZh),
	)
	lines := make([]string, 0, len(s.items)+1)
	lines = append(lines, truncateColumns(header, width))
	for i, it := range s.items {
		pointer := "  "
		if i == s.cursor {
			pointer = "> "
		}
		desc := lang.Text(it.DescEn, it.DescZh)
		var row string
		if desc != "" {
			row = fmt.Sprintf("%s%-*s  %s", pointer, labelWidth, it.displayLabel(), desc)
		} else {
			row = fmt.Sprintf("%s%s", pointer, it.displayLabel())
		}
		lines = append(lines, truncateColumns(row, width))
	}
	return lines
}

// runSingleSelectTUI runs an inline raw-mode single-select picker on a real terminal.
func runSingleSelectTUI(
	ctx context.Context,
	lang locale.Language,
	titleEn, titleZh string,
	summaryEn, summaryZh string,
	items []pickerItem,
	defaultIdx int,
	inFile *os.File,
	outFile *os.File,
) (chosen pickerItem, err error) {
	if len(items) == 0 {
		return pickerItem{}, errors.New("no selectable options")
	}
	if err := ctx.Err(); err != nil {
		return pickerItem{}, lang.Localize(err)
	}
	state := newSinglePickerState(titleEn, titleZh, items, defaultIdx)

	fd := int(inFile.Fd())
	origState, err := term.MakeRaw(fd)
	if err != nil {
		return pickerItem{}, err
	}
	defer func() { err = errors.Join(err, term.Restore(fd, origState)) }()

	reader, err := cancelreader.NewReader(inFile)
	if err != nil {
		return pickerItem{}, err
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
				buf.WriteString("\x1b[1;36m")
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
			return pickerItem{}, lang.Localize(ctx.Err())
		}
		if rerr != nil {
			clearPicker()
			if errors.Is(rerr, io.EOF) {
				return pickerItem{}, lang.Localize(context.Canceled)
			}
			return pickerItem{}, rerr
		}
		data := buf[:n]
		for len(data) > 0 {
			switch data[0] {
			case 0x03, 0x04: // Ctrl+C / Ctrl+D
				clearPicker()
				return pickerItem{}, lang.Localize(context.Canceled)
			case '\r', '\n':
				picked := state.current()
				clearPicker()
				if summaryEn != "" || summaryZh != "" {
					_, _ = fmt.Fprintf(outFile, "%s: %s\r\n", lang.Text(summaryEn, summaryZh), picked.displayLabel())
				}
				return picked, nil
			case 'k', 'K':
				state.moveUp()
				data = data[1:]
			case 'j', 'J':
				state.moveDown()
				data = data[1:]
			case 'q', 'Q':
				clearPicker()
				return pickerItem{}, lang.Localize(context.Canceled)
			case 0x1b:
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
					return pickerItem{}, lang.Localize(context.Canceled)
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

// selectSingleOption displays the single-select TUI on a real TTY, or falls back to a numbered
// line prompt (accepting 1-based number, value, or empty line for default) for piped/test input.
func selectSingleOption(
	ctx context.Context,
	lang locale.Language,
	titleEn, titleZh string,
	summaryEn, summaryZh string,
	items []pickerItem,
	defaultIdx int,
	in io.Reader,
	out io.Writer,
	readLine func(string) (string, error),
) (pickerItem, error) {
	if len(items) == 0 {
		return pickerItem{}, errors.New("no selectable options")
	}
	if defaultIdx < 0 || defaultIdx >= len(items) {
		defaultIdx = 0
	}
	if inFile, outFile, ok := isRealInteractiveTTY(in, out); ok {
		return runSingleSelectTUI(ctx, lang, titleEn, titleZh, summaryEn, summaryZh, items, defaultIdx, inFile, outFile)
	}
	display := out
	if inFile, okIn := in.(*os.File); okIn && term.IsTerminal(int(inFile.Fd())) {
		if outFile, okOut := out.(*os.File); !okOut || !term.IsTerminal(int(outFile.Fd())) {
			display = os.Stderr
		}
	}
	_, _ = fmt.Fprintln(display, lang.Text(titleEn, titleZh)+":")
	for i, it := range items {
		desc := lang.Text(it.DescEn, it.DescZh)
		if desc != "" {
			_, _ = fmt.Fprintf(display, "  %d) %-14s %s\n", i+1, it.displayLabel(), desc)
		} else {
			_, _ = fmt.Fprintf(display, "  %d) %s\n", i+1, it.displayLabel())
		}
	}
	fallback := strconv.Itoa(defaultIdx + 1)
	label := fmt.Sprintf("%s [%s]: ", lang.Text("Choose an option", "请输入编号或名称"), fallback)
	for {
		if err := ctx.Err(); err != nil {
			return pickerItem{}, lang.Localize(err)
		}
		raw, err := readLine(label)
		if err != nil && (raw == "" || !errors.Is(err, io.EOF)) {
			return pickerItem{}, err
		}
		v := strings.TrimSpace(raw)
		if v == "" {
			return items[defaultIdx], nil
		}
		if n, convErr := strconv.Atoi(v); convErr == nil && n >= 1 && n <= len(items) {
			return items[n-1], nil
		}
		for _, it := range items {
			if strings.EqualFold(v, it.Value) || strings.EqualFold(v, it.displayLabel()) {
				return it, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return pickerItem{}, locale.Errorf("invalid selection %q", "无效选择 %q", v)
		}
		_, _ = fmt.Fprintf(display, lang.Text("Enter a number from 1 to %d.\n", "请输入 1 到 %d 的编号。\n"), len(items))
	}
}

// multiPickerState holds the state of an inline multi-select checkbox TUI.
type multiPickerState struct {
	titleEn  string
	titleZh  string
	items    []pickerItem
	defaults []string
	cursor   int
	selected map[string]bool
	errMsg   string
	validate func(selected []string) ([]string, error)
}

func newMultiPickerState(titleEn, titleZh string, items []pickerItem, defaults []string, validate func([]string) ([]string, error)) *multiPickerState {
	sel := make(map[string]bool, len(defaults))
	for _, v := range defaults {
		sel[v] = true
	}
	return &multiPickerState{
		titleEn:  titleEn,
		titleZh:  titleZh,
		items:    items,
		defaults: defaults,
		selected: sel,
		validate: validate,
	}
}

func (s *multiPickerState) moveUp() {
	if len(s.items) == 0 {
		return
	}
	s.cursor = (s.cursor - 1 + len(s.items)) % len(s.items)
	s.errMsg = ""
}

func (s *multiPickerState) moveDown() {
	if len(s.items) == 0 {
		return
	}
	s.cursor = (s.cursor + 1) % len(s.items)
	s.errMsg = ""
}

func (s *multiPickerState) toggleCurrent() {
	if len(s.items) == 0 {
		return
	}
	v := s.items[s.cursor].Value
	if s.selected[v] {
		delete(s.selected, v)
	} else {
		s.selected[v] = true
	}
	s.errMsg = ""
}

func (s *multiPickerState) toggleAll() {
	allSelected := len(s.items) > 0 && len(s.selected) == len(s.items)
	clear(s.selected)
	if !allSelected {
		for _, it := range s.items {
			s.selected[it.Value] = true
		}
	} else {
		for _, v := range s.defaults {
			s.selected[v] = true
		}
	}
	s.errMsg = ""
}

func (s *multiPickerState) selectedValues() []string {
	var out []string
	for _, it := range s.items {
		if s.selected[it.Value] {
			out = append(out, it.Value)
		}
	}
	return out
}

func (s *multiPickerState) confirm(lang locale.Language) ([]string, bool) {
	picked := s.selectedValues()
	if s.validate != nil {
		resolved, err := s.validate(picked)
		if err != nil {
			s.errMsg = lang.Localize(err).Error()
			return nil, false
		}
		return resolved, true
	}
	return picked, true
}

func (s *multiPickerState) renderLines(lang locale.Language, width int) []string {
	labelWidth := 0
	for _, it := range s.items {
		if l := len(it.displayLabel()); l > labelWidth && l <= 20 {
			labelWidth = l
		}
	}
	if labelWidth < 10 {
		labelWidth = 10
	}
	header := fmt.Sprintf(
		lang.Text("%s (↑/↓ move, Space toggle, a all/reset, Enter confirm, Ctrl+C cancel):", "%s（↑/↓ 移动，空格 勾选/取消，a 全选/重置，回车 确认，Ctrl+C 取消）："),
		lang.Text(s.titleEn, s.titleZh),
	)
	lines := make([]string, 0, len(s.items)+3)
	lines = append(lines, truncateColumns(header, width))
	for i, it := range s.items {
		pointer := "  "
		if i == s.cursor {
			pointer = "> "
		}
		box := "[ ]"
		if s.selected[it.Value] {
			box = "[x]"
		}
		desc := lang.Text(it.DescEn, it.DescZh)
		var row string
		if desc != "" {
			row = fmt.Sprintf("%s%s %-*s %s", pointer, box, labelWidth, it.displayLabel(), desc)
		} else {
			row = fmt.Sprintf("%s%s %s", pointer, box, it.displayLabel())
		}
		lines = append(lines, truncateColumns(row, width))
	}
	picked := s.selectedValues()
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

// runMultiSelectTUI runs an inline raw-mode multi-select checkbox picker on a real terminal.
func runMultiSelectTUI(
	ctx context.Context,
	lang locale.Language,
	summaryEn, summaryZh string,
	state *multiPickerState,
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
			case 0x03, 0x04:
				clearPicker()
				return nil, lang.Localize(context.Canceled)
			case '\r', '\n':
				if picked, ok := state.confirm(lang); ok {
					clearPicker()
					if summaryEn != "" || summaryZh != "" {
						val := lang.Text("(none)", "（无）")
						if len(picked) > 0 {
							val = strings.Join(picked, ", ")
						}
						_, _ = fmt.Fprintf(outFile, "%s: %s\r\n", lang.Text(summaryEn, summaryZh), val)
					}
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
			case 0x1b:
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
