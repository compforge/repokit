package state

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/process"
)

// WithCheckoutResources excludes concurrent checkout mutation and cleanup while a consumer uses resources.
// +spec=Use the same cross-process lease as Python preparation and Go cleanup, without a hidden 30-second operation budget.
// +link=component://docs/depot.md
func WithCheckoutResources(ctx context.Context, repo string, paths []string, fn func(context.Context) error) (err error) {
	defer func() { err = errs.Wrap(err, "state.resource_lease_failed", "state.use_resources", repo) }()
	info, err := Checkout(ctx, repo)
	if err != nil {
		return err
	}
	unlock, err := repositoryLease(ctx, filepath.Join(info.CommonDir, "repokit-worktrees.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	pending, _, err := pendingReleases(ctx, info.Root, true)
	if err != nil {
		return err
	}
	for _, name := range paths {
		if !safeRelative(name) {
			return fmt.Errorf("invalid checkout resource path %q", name)
		}
		for releasing := range pending {
			a, b := filepath.Join(info.Root, name), filepath.Join(info.Root, releasing)
			if withinDirectory(a, b) || withinDirectory(b, a) {
				return fmt.Errorf("resource release pending for %s; run worktree clean", releasing)
			}
		}
	}
	return fn(ctx)
}

const checkoutInUse = "checkout_in_use"

// AcquireCheckoutUse protects execution from RepoKit reclamation until release.
// +spec=Using a nested checkout pins its physical enclosing checkouts. Siblings can still be reclaimed.
// +link=component://docs/worktrees.md
func AcquireCheckoutUse(ctx context.Context, repo string) (release func(), err error) {
	defer func() { err = errs.Wrap(err, "state.resource_lease_failed", "state.checkout_use", repo) }()
	root, err := process.CheckoutPath(ctx, repo, "--show-toplevel")
	if err != nil {
		return nil, err
	}
	marker := filepath.Join(root, ".git")
	var original os.FileInfo
	var held []func()
	unlock := func() {
		for i := len(held) - 1; i >= 0; i-- {
			held[i]()
		}
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	for dir := root; ; dir = filepath.Dir(dir) {
		info, statErr := os.Lstat(filepath.Join(dir, ".git"))
		switch {
		case statErr == nil:
			if dir == root {
				original = info
			}
			done, lockErr := git.LockDirectory(ctx, dir, false)
			if lockErr != nil {
				return nil, lockErr
			}
			held = append(held, done)
		case dir == root || !errors.Is(statErr, os.ErrNotExist):
			return nil, statErr
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	current, err := os.Lstat(marker)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(original, current) {
		return nil, fmt.Errorf("checkout changed while acquiring use: %s", root)
	}
	return unlock, nil
}
