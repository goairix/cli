package scaffold

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"syscall"
)

// Darwin's volfs path follows an open inode even when its enclosing directories move.
func anchoredPath(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	stat := info.Sys().(*syscall.Stat_t)
	path := fmt.Sprintf("/.vol/%d/%d", stat.Dev, stat.Ino)
	mounted, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cannot anchor candidate on this volume: %w", err)
	}
	if !os.SameFile(mounted, info) {
		return "", fmt.Errorf("candidate filesystem identity changed")
	}
	return path, nil
}

func publish(parent *os.File, dir, target string) error {
	fd := int(parent.Fd())
	return unix.RenameatxNp(fd, dir, fd, target, unix.RENAME_EXCL)
}
