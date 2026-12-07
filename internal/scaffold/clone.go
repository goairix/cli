package scaffold

import (
	"context"
	"os"
)

// CloneBranch runs Git in the held staging directory. A tag would detach HEAD and is rejected.
func CloneBranch(ctx context.Context, dir *os.Root, repo, branch string) error {
	return cloneSource(ctx, dir, repo, branch, "")
}

// CloneCommit starts a local development branch at an immutable release commit.
func CloneCommit(ctx context.Context, dir *os.Root, repo, branch, commit string) error {
	return cloneSource(ctx, dir, repo, branch, commit)
}

func cloneSource(ctx context.Context, dir *os.Root, repo, branch, commit string) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cwd, err := anchoredPath(f)
	if err != nil {
		return err
	}
	if commit != "" {
		if err := runChild(ctx, cwd, "git", "-c", "protocol.ext.allow=never", "clone", "--no-local", "--no-recurse-submodules", "--no-checkout", "--", repo, "."); err != nil {
			return err
		}
		return runChild(ctx, cwd, "git", "switch", "-c", branch, commit)
	}
	if err := runChild(ctx, cwd, "git", "-c", "protocol.ext.allow=never", "clone",
		"--no-local", "--no-recurse-submodules", "--single-branch", "--no-tags", "--branch="+branch, "--", repo, ".",
	); err != nil {
		return err
	}
	return runChild(ctx, cwd, "git", "symbolic-ref", "--quiet", "HEAD")
}
