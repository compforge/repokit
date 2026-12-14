package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	depotdata "github.com/compforge/repokit/toolkit/go/internal/depot"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
)

// releaseJournal lives outside disposable contents and is shared with Python.
type releaseJournal map[string][2]uint64

const releaseJournalName = "repokit-releases.json"

func pendingReleases(ctx context.Context, root string, recover bool) (releaseJournal, string, error) {
	info, err := Checkout(ctx, root)
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(info.GitDir, releaseJournalName)
	journal := releaseJournal{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return journal, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	if err = json.Unmarshal(data, &journal); err != nil {
		return nil, path, err
	}
	originalCount := len(journal)
	for relative := range journal {
		if !safeRelative(relative) || filepath.Clean(relative) != relative {
			return nil, path, fmt.Errorf("unsafe release journal path: %q", relative)
		}
		_, err := os.Lstat(filepath.Join(root, relative))
		if errors.Is(err, os.ErrNotExist) {
			delete(journal, relative)
			continue
		}
		if err != nil {
			return nil, path, err
		}
	}
	// +spec=`A completed deletion must be retired before the environment can be prepared again.`
	if recover && len(journal) != originalCount {
		if err := writeReleaseJournal(path, journal); err != nil {
			return nil, path, err
		}
		slog.Info("retired completed environment releases", "checkout", root, "count", originalCount-len(journal))
	}
	return journal, path, nil
}

func writeReleaseJournal(path string, journal releaseJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".repokit-releases-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	err = file.Sync()
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

// +spec=`Deletion retains its ownership journal until completion and refuses replaced directories.`
func releaseEnvironment(ctx context.Context, root, directory string) (int64, error) {
	journal, path, err := pendingReleases(ctx, root, true)
	if err != nil {
		return 0, err
	}
	stat, err := os.Lstat(directory)
	if err != nil {
		return 0, err
	}
	if !stat.IsDir() {
		return 0, fmt.Errorf("environment is not a directory: %s", directory)
	}
	relative, err := filepath.Rel(root, directory)
	if err != nil {
		return 0, err
	}
	identity := directoryIdentity(stat)
	if previous, ok := journal[relative]; ok && identity != previous {
		return 0, fmt.Errorf("environment identity changed during release: %s", relative)
	}
	journal[relative] = identity
	if err = writeReleaseJournal(path, journal); err != nil {
		return 0, err
	}
	// Stop between entries, retaining the lease until all in-flight deletion has stopped.
	size, err := removeEnvironmentContents(ctx, directory)
	if err != nil {
		return size, err
	}
	delete(journal, relative)
	return size, writeReleaseJournal(path, journal)
}

// Count regular files during removal so a real release needs no separate size walk.
func removeEnvironmentContents(ctx context.Context, path string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	stat, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var size int64
	if stat.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return 0, err
		}
		for _, entry := range entries {
			n, err := removeEnvironmentContents(ctx, filepath.Join(path, entry.Name()))
			size += n
			if err != nil {
				return size, err
			}
		}
	}
	if err := os.Remove(path); err != nil {
		return size, err
	}
	if stat.Mode().IsRegular() {
		size = stat.Size()
	}
	return size, nil
}

// lockDepotCheckouts holds nested clone topology stable through inspection and release.
// The caller already owns the enclosing topology and exclusive checkout leases.
func lockDepotCheckouts(ctx context.Context, root string) ([]depotdata.CheckoutBins, func(), error) {
	roots, err := depotdata.Discover(ctx, root)
	if err != nil {
		return nil, nil, err
	}
	// Empty nested checkouts only need a lease when they have a release to recover.
	selected := roots[:1]
	unlocks := []func(){}
	release := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	if len(roots) > 1 {
		parent, err := worktree.Local(ctx, root)
		if err != nil {
			return nil, nil, err
		}
		seen := map[string]bool{parent.CommonDir: true}
		for _, child := range roots[1:] {
			if len(child.Kinds) == 0 {
				if _, err := os.Lstat(filepath.Join(child.GitDir, releaseJournalName)); errors.Is(err, os.ErrNotExist) {
					continue
				} else if err != nil {
					release()
					return nil, nil, err
				}
			}
			info, err := worktree.Local(ctx, child.Root)
			if err != nil {
				release()
				return nil, nil, err
			}
			if info.Root != child.Root || info.GitDir != child.GitDir || info.Linked {
				release()
				return nil, nil, fmt.Errorf("nested checkout identity changed: %s", child.Root)
			}
			selected = append(selected, child)
			if seen[info.CommonDir] {
				continue
			}
			unlock, err := topologyLease(ctx, info.CommonDir, true)
			if err != nil {
				release()
				return nil, nil, err
			}
			seen[info.CommonDir] = true
			unlocks = append(unlocks, unlock)
		}
	}
	return selected, release, nil
}

const trackedContent = "tracked_content"

var errTrackedContent = errors.New("environment contains tracked files")

type environmentDirectory struct {
	skipReason  string
	owner, path string
	err         error
}

// checkoutEnvironments inspects all candidates before coalescing overlapping paths.
// +spec=A rejected Bin protects overlapping candidates while independent Bins can be released.
func checkoutEnvironments(ctx context.Context, roots []depotdata.CheckoutBins, policy *WorktreePolicy, recover bool) ([]environmentDirectory, error) {
	var result []environmentDirectory
	for i, bins := range roots {
		pending, _, err := pendingReleases(ctx, bins.Root, recover)
		if err != nil {
			return nil, err
		}
		paths := make(map[string]error)
		for name := range bins.Kinds {
			paths[name] = nil
		}
		for name := range pending {
			paths[filepath.Clean(name)] = nil
		}
		if i == 0 && policy != nil {
			for _, output := range policy.Outputs {
				name := filepath.Clean(output)
				if _, known := paths[name]; known {
					continue
				}
				if _, err := os.Lstat(filepath.Join(bins.Root, name)); errors.Is(err, os.ErrNotExist) {
					continue
				} else if err != nil {
					paths[name] = err
					continue
				}
				_, err := worktreeQuery(ctx, bins.Root, "check-ignore", "--quiet", "--", name)
				if err != nil {
					err = fmt.Errorf("environment is not ignored: %s: %w", name, err)
				}
				paths[name] = err
			}
		}
		names := slices.Sorted(maps.Keys(paths))
		blocked := map[string]bool{}
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if paths[name] == nil {
				paths[name] = verifyBin(ctx, bins, name, pending)
			}
			if paths[name] != nil {
				for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
					blocked[parent] = true
				}
			}
		}
		// Report the outermost release once. A failed child vetoes its enclosing
		// release, but separately verified siblings can still proceed.
		selected := map[string]bool{}
		for _, name := range names {
			dir := filepath.Join(bins.Root, name)
			err := paths[name]
			if err == nil && blocked[name] {
				err = fmt.Errorf("Bin contains a protected candidate: %s", dir)
			} else if err == nil {
				covered := false
				for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
					if selected[parent] || paths[parent] != nil {
						covered = true
						break
					}
				}
				if covered {
					continue
				}
				selected[name] = true
			}
			candidate := environmentDirectory{owner: bins.Root, path: dir, err: err}
			if _, recovering := pending[name]; !recovering && errors.Is(err, errTrackedContent) && bins.Kinds[name] != "" {
				candidate.skipReason = trackedContent
				candidate.err = nil
			}
			result = append(result, candidate)
		}
	}
	return result, nil
}

func verifyBin(ctx context.Context, bins depotdata.CheckoutBins, name string, pending releaseJournal) error {
	root := bins.Root
	directory := filepath.Join(root, name)
	for _, ancestor := range bins.Enclosing {
		if err := checkUntrackedBin(ctx, ancestor, directory); err != nil {
			return err
		}
	}
	physical, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return err
	}
	stat, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if previous, ok := pending[name]; ok && previous != directoryIdentity(stat) {
		return fmt.Errorf("environment identity changed during release: %s", name)
	}
	if physical != directory || !stat.IsDir() || !withinDirectory(root, directory) {
		return fmt.Errorf("unsafe environment path: %s", directory)
	}
	owner, err := worktreeQuery(ctx, filepath.Dir(directory), "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if strings.TrimSuffix(owner, "\n") != root {
		return fmt.Errorf("Bin crosses checkout boundary: %s", directory)
	}
	if err := checkUntrackedBin(ctx, root, directory); err != nil {
		return err
	}
	return filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "objects" {
			if database, err := git.HasObjectDatabase(filepath.Dir(path)); err != nil {
				return err
			} else if database {
				return fmt.Errorf("environment contains Git object database: %s", filepath.Dir(path))
			}
		}
		if entry.Name() == ".git" {
			return fmt.Errorf("environment contains nested repository: %s", path)
		}
		return nil
	})
}

func checkUntrackedBin(ctx context.Context, root, directory string) error {
	relative, err := filepath.Rel(root, directory)
	if err != nil {
		return err
	}
	tracked, err := worktreeQuery(ctx, root, "--literal-pathspecs", "ls-files", "-z", "--", relative)
	if err != nil {
		return err
	}
	if tracked != "" {
		return fmt.Errorf("%w in %s: %s", errTrackedContent, root, relative)
	}
	return nil
}
