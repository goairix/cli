//go:build !windows

package stack

import (
	"fmt"
	"os"
)

func mkdirPrivateAt(root *os.Root, name string) error {
	return root.Mkdir(name, 0700)
}

func checkPrivateDir(path string, info os.FileInfo) error {
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("expected a private directory at %s", path)
	}
	return nil
}
