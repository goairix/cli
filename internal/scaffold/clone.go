package scaffold

import (
	"context"
	"os"
)

// CloneBranch runs Git in the held staging directory. A tag would detach HEAD and is rejected.
func CloneBranch(ctx context.Context, dir *os.Root, repo, branch string) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cwd, err := anchoredPath(f)
	if err != nil {
		return err
	}
	if err := runChild(ctx, cwd, "git", "-c", "protocol.ext.allow=never", "clone",
		"--no-local", "--no-recurse-submodules", "--single-branch", "--no-tags", "--branch="+branch, "--", repo, ".",
	); err != nil {
		return err
	}
	return runChild(ctx, cwd, "git", "symbolic-ref", "--quiet", "HEAD")
}
