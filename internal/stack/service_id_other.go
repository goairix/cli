//go:build !darwin && !linux

package stack

import (
	"errors"
	"os"
)

func directoryID(*os.Root) (string, error) {
	return "", errors.New("recoverable service creation requires Linux or macOS")
}
