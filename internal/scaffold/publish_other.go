//go:build !darwin && !linux

package scaffold

import "errors"

func publish(dir, target string) error {
	return errors.New("atomic project publication requires Linux or macOS")
}
