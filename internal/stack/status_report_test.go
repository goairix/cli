package stack

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatusReportStreamsInOrderWithBoundedProbes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan int, 6)
	var report statusReport
	report.pending.WriteString("resources\n")
	var release [6]chan struct{}
	var active atomic.Int32
	for i := range release {
		release[i] = make(chan struct{})
		report.probe(func(ctx context.Context) (string, error) {
			if n := active.Add(1); n > 4 {
				t.Errorf("too many simultaneous probes: %d", n)
			}
			defer active.Add(-1)
			started <- i
			select {
			case <-release[i]:
				return fmt.Sprintf("probe %d\n", i), nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
	}
	report.pending.WriteString("end\n")
	reader, writer := io.Pipe()
	defer func() { _ = reader.Close() }()
	go func() { _ = writer.CloseWithError(report.write(ctx, writer)) }()
	buf := bufio.NewReader(reader)
	if line, err := buf.ReadString('\n'); err != nil || line != "resources\n" {
		t.Fatalf("first line before probes finish: %q, %v", line, err)
	}
	next := func() int {
		t.Helper()
		select {
		case i := <-started:
			return i
		case <-ctx.Done():
			t.Fatal("waiting for concurrent probes")
			return -1
		}
	}
	seen := make(map[int]bool)
	for range 4 {
		seen[next()] = true
	}
	for i := range 4 {
		if !seen[i] {
			t.Fatalf("unexpected first probes: %v", seen)
		}
	}
	// Free one worker while probe 0 is still blocked. Later results must keep their order.
	close(release[1])
	if i := next(); i != 4 {
		t.Fatalf("next probe = %d", i)
	}
	close(release[4])
	if i := next(); i != 5 {
		t.Fatalf("last probe = %d", i)
	}
	for _, i := range []int{5, 3, 2, 0} {
		close(release[i])
	}
	got, err := io.ReadAll(buf)
	if err != nil || string(got) != "probe 0\nprobe 1\nprobe 2\nprobe 3\nprobe 4\nprobe 5\nend\n" {
		t.Fatalf("report out of order: %q, %v", got, err)
	}
}

func TestStatusReportCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var report statusReport
	started := make(chan struct{})
	exited := make(chan struct{})
	report.probe(func(ctx context.Context) (string, error) {
		close(started)
		defer close(exited)
		<-ctx.Done()
		return "", ctx.Err()
	})
	done := make(chan error, 1)
	go func() { done <- report.write(ctx, io.Discard) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled status: %v", err)
	}
	select {
	case <-exited:
	default:
		t.Fatal("probe still running after cancellation")
	}
}

func TestStatusReportRetainsOutputOnProbeError(t *testing.T) {
	var report statusReport
	report.pending.WriteString("project\n")
	report.probe(func(context.Context) (string, error) { return "", io.ErrUnexpectedEOF })
	report.pending.WriteString("after failure\n")
	var out strings.Builder
	if err := report.write(t.Context(), &out); !errors.Is(err, io.ErrUnexpectedEOF) || out.String() != "project\n" {
		t.Fatalf("partial report: %q, %v", out.String(), err)
	}
}
