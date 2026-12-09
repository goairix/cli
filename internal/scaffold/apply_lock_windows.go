package scaffold

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// WithDirectoryLock keys a kernel object by NTFS identity, including across path aliases.
// The last handle closes automatically when its process exits.
func WithDirectoryLock(ctx context.Context, root string, fn func(*os.Root) error) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	f, err := r.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var id windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &id); err != nil {
		return err
	}
	key, err := windows.UTF16PtrFromString(fmt.Sprintf(`Global\GoairixDirectory-%08x-%08x%08x`, id.VolumeSerialNumber, id.FileIndexHigh, id.FileIndexLow))
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Atomic creation acquires the lock without tying a Go goroutine to an OS thread.
		h, err := windows.CreateMutexEx(nil, key, 0, windows.SYNCHRONIZE)
		if err == nil {
			defer func() { _ = windows.CloseHandle(h) }()
			return fn(r)
		}
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return err
		}
		_ = windows.CloseHandle(h)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
