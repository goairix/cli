//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package scaffold

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// The kernel releases the directory lock even if code generation or the writer is killed.
func WithDirectoryLock(ctx context.Context, root string, fn func(*os.Root) error) error {
	d, err := os.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	for {
		err = unix.Flock(int(d.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	locked, err := d.Stat()
	if err != nil {
		return err
	}
	opened, err := r.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(locked, opened) {
		return errors.New("directory changed while acquiring lock")
	}
	return fn(r)
}
