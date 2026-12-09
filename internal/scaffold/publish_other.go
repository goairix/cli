//go:build !windows && !darwin && !linux

package scaffold

import (
	"errors"
	"os"
)

func anchoredPath(*os.File) (string, error) {
	return "", errors.New("anchored project generation requires Linux or macOS")
}
func publish(*os.File, string, string) error {
	return errors.New("atomic project publication requires Linux or macOS")
}
