//go:build !darwin && !linux && !windows

package stack

import (
	"errors"
	"os"
)

func directoryID(*os.Root) (string, error) {
	return "", errors.New("recoverable service creation requires Linux, macOS, or Windows")
}
