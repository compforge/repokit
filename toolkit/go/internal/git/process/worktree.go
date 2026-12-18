package process

import (
	"context"
	"fmt"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	"path/filepath"
	"strings"
	"time"
)

// AddWorktree creates a checkout without resetting or forcibly reusing branches.
func AddWorktree(ctx context.Context, repo, path, ref, branch string, detach bool) command.Result {
	args := []string{"worktree", "add"}
	if branch != "" {
		args = append(args, "-b", branch)
	}
	if detach {
		args = append(args, "--detach")
	}
	return command.Run(ctx, repo, 2*time.Minute, append(args, "--", path, ref)...)
}

func WorktreeRecords(ctx context.Context, repo string) (string, error) {
	result := command.Run(ctx, repo, 5*time.Second, "worktree", "list", "--porcelain", "-z")
	return result.Stdout, result.Err
}

// CheckoutPaths asks native Git to resolve discovery, trust and configuration together.
// A newline inside a path makes the combined output ambiguous; query each field separately then.
func CheckoutPaths(ctx context.Context, path string) (root, gitDir, commonDir string, err error) {
	flags := []string{"--show-toplevel", "--git-dir", "--git-common-dir"}
	result := checkoutQuery(ctx, path, flags...)
	if result.Err != nil {
		return "", "", "", result.Err
	}
	paths := strings.Split(strings.TrimSuffix(result.Stdout, "\n"), "\n")
	if len(paths) != len(flags) {
		paths = make([]string, len(flags))
		for i, flag := range flags {
			paths[i], err = CheckoutPath(ctx, path, flag)
			if err != nil {
				return "", "", "", err
			}
		}
	} else {
		for i, value := range paths {
			paths[i], err = filepath.EvalSymlinks(value)
			if err != nil {
				return "", "", "", err
			}
		}
	}
	return paths[0], paths[1], paths[2], nil
}

func checkoutQuery(ctx context.Context, path string, flags ...string) command.Result {
	start := time.Now()
	result := command.Run(ctx, path, 5*time.Second, append([]string{"rev-parse", "--path-format=absolute"}, flags...)...)
	if result.Err != nil {
		result.Err = fmt.Errorf("checkout %q: git rev-parse %s after %s: %w", path, strings.Join(flags, " "), time.Since(start).Round(time.Millisecond), result.Err)
	}
	return result
}

func CheckoutPath(ctx context.Context, path, flag string) (string, error) {
	result := checkoutQuery(ctx, path, flag)
	if result.Err != nil {
		return "", result.Err
	}
	return filepath.EvalSymlinks(strings.TrimSuffix(result.Stdout, "\n"))
}
