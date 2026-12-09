package scaffold

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsDirectoryChild(t *testing.T) {
	root := os.Getenv("GOAIRIX_TEST_DIRECTORY")
	if root == "" {
		return
	}
	switch name := os.Getenv("GOAIRIX_TEST_CANDIDATE"); name {
	case "":
		err := WithDirectoryLock(t.Context(), root, func(*os.Root) error {
			fmt.Println("locked")
			_, err := io.Copy(io.Discard, os.Stdin)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	default:
		p, err := os.OpenRoot(root)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = p.Close() }()
		d, err := p.OpenRoot(name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = d.Close() }()
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		if err := PublishCandidate(p, d, name, "result"); errors.Is(err, os.ErrExist) {
			os.Exit(42)
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func directoryChild(t *testing.T, root, name string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWindowsDirectoryChild$")
	cmd.Env = append(os.Environ(), "GOAIRIX_TEST_DIRECTORY="+root, "GOAIRIX_TEST_CANDIDATE="+name)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	return cmd, in
}

func TestWindowsDirectoryPublication(t *testing.T) {
	root := t.TempDir()
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	var procs []*exec.Cmd
	var inputs []io.WriteCloser
	for _, name := range []string{"候选 一", "候选 二"} {
		if err := r.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		if err := r.WriteFile(filepath.Join(name, "owner"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		cmd, in := directoryChild(t, root, name)
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		procs = append(procs, cmd)
		inputs = append(inputs, in)
	}
	for _, in := range inputs {
		if err := in.Close(); err != nil {
			t.Fatal(err)
		}
	}
	winners := 0
	for _, cmd := range procs {
		var exit *exec.ExitError
		if err := cmd.Wait(); err == nil {
			winners++
		} else if !errors.As(err, &exit) || exit.ExitCode() != 42 {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d successful publications", winners)
	}
	data, err := r.ReadFile("result/owner")
	if err != nil || (string(data) != "候选 一" && string(data) != "候选 二") {
		t.Fatalf("unexpected result %q: %v", data, err)
	}
	if err := r.Mkdir("empty", 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.Mkdir("source", 0700); err != nil {
		t.Fatal(err)
	}
	d, err := r.OpenRoot("source")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if err := PublishCandidate(r, d, "source", "empty"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("occupied empty destination: %v", err)
	}
	f, path, err := openWorkingDir(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(root, "moved")); err == nil {
		t.Fatal("renamed pinned working directory")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Rename("source", "moved"); err != nil {
		t.Fatal(err)
	}
	if err := r.Mkdir("source", 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("source/keep", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveCandidate(r, d, "source"); err == nil {
		t.Fatal("cleaned replaced candidate")
	}
	if _, err := r.Stat("source/keep"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveCandidate(r, d, "moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Stat("moved"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed name: %v", err)
	}
}

func TestWindowsDirectoryLockProcessDeath(t *testing.T) {
	root := t.TempDir()
	cmd, in := directoryChild(t, root, "")
	defer func() { _ = in.Close() }()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("waiting for lock: %q, %v", line, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	err = WithDirectoryLock(ctx, root, func(*os.Root) error { t.Fatal("concurrent lock"); return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	retry, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if err := WithDirectoryLock(retry, root, func(*os.Root) error { return nil }); err != nil {
		t.Fatal(err)
	}
}
