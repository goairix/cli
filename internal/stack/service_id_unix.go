//go:build darwin || linux

package stack

import (
	"fmt"
	"os"
	"syscall"
)

func directoryID(r *os.Root) (string, error) {
	i, err := r.Stat(".")
	if err != nil {
		return "", err
	}
	s := i.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x", s.Dev, s.Ino), nil
}
