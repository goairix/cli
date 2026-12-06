package scaffold

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
)

func anchoredPath(f *os.File) (string, error) {
	return fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), f.Fd()), nil
}

func publish(parent *os.File, dir, target string) error {
	fd := int(parent.Fd())
	return unix.Renameat2(fd, dir, fd, target, unix.RENAME_NOREPLACE)
}
