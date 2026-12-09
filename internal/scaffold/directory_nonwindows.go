//go:build !windows

package scaffold

import (
	"errors"
	"os"
)

func openWorkingDir(dir *os.Root) (*os.File, string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, "", err
	}
	path, err := anchoredPath(f)
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	return f, path, nil
}

func finishCandidate(parent, dir *os.Root, name, target string) error {
	if target == "" {
		return parent.Remove(name)
	}
	f, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := publish(f, name, target); err != nil {
		return err
	}
	return f.Sync()
}

// SyncDirectory persists directory entries after journal and publication updates.
func SyncDirectory(r *os.Root, path string) error {
	f, err := r.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
