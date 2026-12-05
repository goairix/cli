package scaffold

import "golang.org/x/sys/unix"

func publish(dir, target string) error { return unix.RenamexNp(dir, target, unix.RENAME_EXCL) }
