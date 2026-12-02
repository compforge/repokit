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

const worktreeLock = "repokit-worktrees.lock"

// topologyLease serializes Go worktree changes and excludes existing exclusive clone-lock users.
// Both steps use the caller's wait policy, including opportunistic ensure maintenance.
func topologyLease(ctx context.Context, common string, wait bool) (func(), error) {
	compat, err := git.AcquireSharedLease(ctx, filepath.Join(common, worktreeLock), wait)
	if err != nil {
		return nil, err
	}
	lock := repositoryLease
	if !wait {
		lock = git.TryAcquireLease
	}
	unlock, err := lock(ctx, filepath.Join(common, "repokit-topology.lock"))
	if err != nil {
		compat()
		return nil, err
	}
	return func() {
		unlock()
		compat()
	}, nil
}

// WithCheckoutResources serializes preparation of this checkout and pins it through the callback.
// +spec=Preparation in one checkout allows sibling worktree maintenance. Exclusive clone-lock clients remain mutually excluded.
// +link=component://docs/depot.md
func WithCheckoutResources(ctx context.Context, repo string, paths []string, fn func(context.Context) error) (err error) {
	defer func() { err = errs.Wrap(err, "state.resource_lease_failed", "state.use_resources", repo) }()
	root, err := process.CheckoutPath(ctx, repo, "--show-toplevel")
	if err != nil {
		return err
	}
	unpin, err := lockCheckoutUse(ctx, root, true)
	if err != nil {
		return err
	}
	defer unpin()
	admin, err := process.CheckoutPath(ctx, root, "--git-dir")
	if err != nil {
		return err
	}
	unlock, err := git.AcquireLease(ctx, filepath.Join(admin, "repokit-depot.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	pending, _, err := pendingReleases(ctx, root, true)
	if err != nil {
		return err
	}
	for _, name := range paths {
		if !safeRelative(name) {
			return fmt.Errorf("invalid checkout resource path %q", name)
		}
		for releasing := range pending {
			a, b := filepath.Join(root, name), filepath.Join(root, releasing)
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
	return lockCheckoutUse(ctx, root, false)
}

// Acquire from the physical outermost checkout inward, matching nested cleanup.
// Preparation also pins the clone protocol used by Python and earlier Go versions.
func lockCheckoutUse(ctx context.Context, root string, preparing bool) (release func(), err error) {
	type checkout struct {
		path   string
		marker os.FileInfo
	}
	var ancestors []checkout
	for dir := root; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			ancestors = append(ancestors, checkout{dir, info})
		} else if dir == root || !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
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
	seen := map[string]bool{}
	for i := len(ancestors) - 1; i >= 0; i-- {
		entry := ancestors[i]
		if preparing {
			common, err := process.CheckoutPath(ctx, entry.path, "--git-common-dir")
			if err != nil {
				return nil, err
			}
			if !seen[common] {
				done, err := git.AcquireSharedLease(ctx, filepath.Join(common, worktreeLock), true)
				if err != nil {
					return nil, err
				}
				held = append(held, done)
				seen[common] = true
			}
		}
		done, err := git.LockDirectory(ctx, entry.path, false)
		if err != nil {
			return nil, err
		}
		held = append(held, done)
		current, err := os.Lstat(filepath.Join(entry.path, ".git"))
		if err != nil {
			return nil, err
		}
		if !os.SameFile(entry.marker, current) {
			return nil, fmt.Errorf("checkout changed while acquiring use: %s", entry.path)
		}
	}
	return unlock, nil
}
