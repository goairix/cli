//go:build !windows && !darwin && !linux && !freebsd && !openbsd && !netbsd && !dragonfly

package scaffold

import (
	"context"
	"fmt"
	"os"
	"runtime"
)

func WithDirectoryLock(_ context.Context, _ string, _ func(*os.Root) error) error {
	return fmt.Errorf("safe add locking is unavailable on %s", runtime.GOOS)
}
