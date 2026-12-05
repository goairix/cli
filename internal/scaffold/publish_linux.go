package scaffold

import "golang.org/x/sys/unix"

func publish(dir, target string) error {
	return unix.Renameat2(unix.AT_FDCWD, dir, unix.AT_FDCWD, target, unix.RENAME_NOREPLACE)
}
