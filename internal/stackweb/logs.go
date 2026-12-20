package stackweb

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goairix/cli/internal/stack"
)

type logEvent struct {
	Target string `json:"target"`
	Line   string `json:"line"`
	Level  string `json:"level"`
}

func (s *consoleServer) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	m, err := stack.Load(s.root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		target = "all"
	}
	tail := 200
	if rawTail := strings.TrimSpace(r.URL.Query().Get("tail")); rawTail != "" {
		if n, convErr := strconv.Atoi(rawTail); convErr == nil && n >= 0 && n <= 2000 {
			tail = n
		}
	}

	isInfra := false
	switch target {
	case "etcd", "etcd-manager", "postgres", "mysql", "redis", "rabbitmq", "minio":
		isInfra = true
	case "all":
	case "gateway":
		if !m.GatewayEnabled() {
			writeJSONError(w, http.StatusNotFound, "gateway is not enabled")
			return
		}
	default:
		if _, exists := m.Services[target]; !exists {
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("unknown log target %q", target))
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-s.ctx.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	var writeMu sync.Mutex
	sendEvent := func(name string, payload any) {
		b, merr := json.Marshal(payload)
		if merr != nil {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		flusher.Flush()
	}
	sendComment := func(comment string) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		_, _ = fmt.Fprintf(w, ": %s\n\n", comment)
		flusher.Flush()
	}

	sendEvent("ready", map[string]string{"target": target})

	// Periodic keepalive comment so browsers/proxies keep the SSE stream open.
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sendComment("keepalive")
			}
		}
	}()

	if isInfra {
		s.streamInfraSSE(ctx, target, tail, sendEvent)
		return
	}

	var targets []string
	if target == "all" {
		if m.GatewayEnabled() {
			targets = append(targets, "gateway")
		}
		aliases := make([]string, 0, len(m.Services))
		for alias := range m.Services {
			aliases = append(aliases, alias)
		}
		slices.Sort(aliases)
		targets = append(targets, aliases...)
	} else {
		targets = []string{target}
	}

	var wg sync.WaitGroup
	for _, t := range targets {
		logPath := filepath.Join(s.root, ".goairix", "logs", t+".log")
		wg.Add(1)
		go func(alias, path string) {
			defer wg.Done()
			tailFileSSE(ctx, alias, path, tail, sendEvent)
		}(t, logPath)
	}
	wg.Wait()
}

func (s *consoleServer) streamInfraSSE(ctx context.Context, target string, tail int, send func(string, any)) {
	pr, pw := io.Pipe()
	stopClose := context.AfterFunc(ctx, func() { _ = pr.Close() })
	defer stopClose()
	go func() {
		err := stack.Logs(ctx, s.root, target, stack.LogOptions{
			Follow: true,
			Tail:   strconv.Itoa(tail),
		}, pw, pw)
		if err != nil && ctx.Err() == nil {
			send("log", logEvent{Target: target, Line: err.Error(), Level: "error"})
		}
		_ = pw.Close()
	}()
	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		send("log", logEvent{Target: target, Line: line, Level: classifyLogLevel(line)})
	}
	_ = pr.Close()
}

func tailFileSSE(ctx context.Context, alias, path string, tailLines int, send func(string, any)) {
	var offset int64
	initialized := false

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	readOnce := func() {
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				offset = 0
				initialized = false
			}
			return
		}
		if !initialized {
			lines, endOff, rerr := readLastLines(path, tailLines)
			if rerr != nil {
				return
			}
			for _, l := range lines {
				send("log", logEvent{Target: alias, Line: l, Level: classifyLogLevel(l)})
			}
			offset = endOff
			initialized = true
			return
		}
		// Handle log truncation (e.g. service restarted and re-created log file).
		if info.Size() < offset {
			offset = 0
		}
		if info.Size() == offset {
			return
		}
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
		reader := bufio.NewReader(f)
		for {
			line, rerr := reader.ReadString('\n')
			if len(line) > 0 {
				if strings.HasSuffix(line, "\n") {
					offset += int64(len(line))
					clean := strings.TrimRight(line, "\r\n")
					send("log", logEvent{Target: alias, Line: clean, Level: classifyLogLevel(clean)})
				} else if rerr == io.EOF {
					// Wait for the trailing newline on the next tick so partial writes aren't split.
					break
				}
			}
			if rerr != nil {
				break
			}
		}
	}

	readOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			readOnce()
		}
	}
}

func readLastLines(path string, maxLines int) ([]string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	size := info.Size()
	if maxLines <= 0 || size == 0 {
		return nil, size, nil
	}

	// Read at most the last 512 KiB for fast initial tailing.
	const maxInitialBytes = 512 * 1024
	start := int64(0)
	if size > maxInitialBytes {
		start = size - maxInitialBytes
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, 0, err
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	endOff := start + int64(len(raw))
	text := string(raw)
	if start > 0 {
		// Drop the potentially truncated first line.
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	text = strings.TrimRight(text, "\r\n")
	if text == "" {
		return nil, endOff, nil
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, endOff, nil
}

func classifyLogLevel(line string) string {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "\"level\":\"error\"") ||
		strings.Contains(lower, "\"level\":\"fatal\"") ||
		strings.Contains(lower, "\"level\":\"panic\"") ||
		strings.Contains(lower, "\terror\t") ||
		strings.Contains(lower, " error ") ||
		strings.Contains(lower, "[error]") ||
		strings.Contains(lower, "panic:") ||
		strings.Contains(lower, "fatal"):
		return "error"
	case strings.Contains(lower, "\"level\":\"warn\"") ||
		strings.Contains(lower, "\twarn\t") ||
		strings.Contains(lower, " warn ") ||
		strings.Contains(lower, "[warn]"):
		return "warn"
	case strings.Contains(lower, "\"level\":\"debug\"") ||
		strings.Contains(lower, "\tdebug\t") ||
		strings.Contains(lower, "[debug]"):
		return "debug"
	default:
		return "info"
	}
}
