// Package worktree adapts Git checkout topology and worktree operations.
package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
)

// WorktreeEntry is a registered Git worktree. The first entry can be a bare or
// separate metadata directory rather than a usable checkout.
type WorktreeEntry struct {
	Path     string
	SHA      string
	Branch   string // Empty for detached HEAD or bare repositories.
	Locked   bool   `json:"-"`
	Prunable bool   `json:"-"`
}

// CheckoutInfo describes Git topology, without caller-specific state placement.
type CheckoutInfo struct {
	Root      string
	GitDir    string
	CommonDir string
	MainRoot  string // Empty when shared metadata cannot identify the main checkout.
	Linked    bool
}

// ListWorktrees reads NUL-delimited Git records; failure never means an empty inventory.
func ListWorktrees(ctx context.Context, repo string) ([]WorktreeEntry, error) {
	records, err := process.WorktreeRecords(ctx, repo)
	if err != nil {
		return nil, err
	}
	var entries []WorktreeEntry
	for _, block := range strings.Split(records, "\x00\x00") {
		var entry WorktreeEntry
		for _, field := range strings.Split(block, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				entry.Path = value
			case "HEAD":
				entry.SHA = value
			case "locked":
				entry.Locked = true
			case "prunable":
				entry.Prunable = true
			case "branch":
				entry.Branch = strings.TrimPrefix(value, "refs/heads/")
			}
		}
		if entry.Path != "" {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// RemovalPath pins Git's worktree selector to one absolute argument for locking and removal.
// Git tries a unique directory suffix before treating the argument as a path relative to repo.
func RemovalPath(ctx context.Context, repo, selector string) (string, error) {
	if selector == "" {
		return "", fmt.Errorf("empty worktree selector")
	}
	entries, err := ListWorktrees(ctx, repo)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if selector == entry.Path {
			return entry.Path, nil
		}
	}
	config := command.Run(ctx, repo, 5*time.Second, "config", "--type=bool", "--default=false", "--get", "core.ignoreCase")
	if config.Err != nil {
		return "", config.Err
	}
	var match string
	for _, entry := range entries {
		offset := len(entry.Path) - len(selector)
		if offset < 0 || (offset > 0 && entry.Path[offset-1] != filepath.Separator) {
			continue
		}
		suffix := entry.Path[offset:]
		if suffix == selector || (config.Stdout == "true\n" && equalFoldGitPath(suffix, selector)) {
			if match != "" {
				match = ""
				break
			}
			match = entry.Path
		}
	}
	if match != "" {
		return match, nil
	}
	// Resolve a relative path against Git's working directory, before cleaning any symlink/.. components.
	path := selector
	if !filepath.IsAbs(path) && repo != "" {
		path = repo + string(filepath.Separator) + path
	}
	physical, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		// A registered worktree may be missing. Resolve its parent before
		// normalizing the final component so symlink/../name keeps its meaning.
		parent, name := filepath.Split(path)
		if parent == "" {
			parent = "."
		}
		physical, err = filepath.EvalSymlinks(parent)
		if err == nil {
			physical = filepath.Join(physical, name)
		}
	}
	if err != nil {
		return "", err
	}
	physical, err = filepath.Abs(physical)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if physical == entry.Path || (config.Stdout == "true\n" && equalFoldGitPath(physical, entry.Path)) {
			return entry.Path, nil
		}
	}
	return "", fmt.Errorf("%q is not a registered worktree", selector)
}

// Git folds ASCII case byte-wise; distinct Unicode paths must retain their identity.
func equalFoldGitPath(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x == y {
			continue
		}
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// Local resolves checkout paths without enumerating registered worktrees.
func Local(ctx context.Context, repo string) (CheckoutInfo, error) {
	var info CheckoutInfo
	var err error
	if info.Root, err = process.CheckoutPath(ctx, repo, "--show-toplevel"); err != nil {
		return info, err
	}
	if _, err = os.Stat(filepath.Join(info.Root, ".git")); err != nil {
		return info, fmt.Errorf("not a checkout: %w", err)
	}
	if info.GitDir, err = process.CheckoutPath(ctx, repo, "--git-dir"); err != nil {
		return info, err
	}
	if info.CommonDir, err = process.CheckoutPath(ctx, repo, "--git-common-dir"); err != nil {
		return info, err
	}
	info.Linked = info.GitDir != info.CommonDir
	return info, nil
}

// Checkout observes the current checkout and shared metadata.
// Separate Git directories never invent a conventional primary checkout.
func Checkout(ctx context.Context, repo string) (CheckoutInfo, error) {
	entries, err := ListWorktrees(ctx, repo)
	if err != nil {
		return CheckoutInfo{}, err
	}
	return WithEntries(ctx, repo, entries)
}

func WithEntries(ctx context.Context, repo string, entries []WorktreeEntry) (CheckoutInfo, error) {
	info, err := Local(ctx, repo)
	if err != nil {
		return info, err
	}

	if len(entries) > 0 {
		if candidate, err := process.CheckoutPath(ctx, entries[0].Path, "--show-toplevel"); err == nil {
			// A metadata directory may masquerade as its own work tree, but has no .git entry.
			if _, err := os.Stat(filepath.Join(candidate, ".git")); err == nil {
				if common, err := process.CheckoutPath(ctx, candidate, "--git-common-dir"); err == nil && common == info.CommonDir {
					info.MainRoot = candidate
				}
			}
		}
	}
	return info, nil
}

// CheckoutEntry is a checkout registration interpreted as a workspace location.
// Path is empty when the primary checkout cannot be located from shared metadata.
type CheckoutEntry struct {
	Path     string
	SHA      string
	Branch   string
	Primary  bool
	Locked   bool `json:"-"`
	Prunable bool `json:"-"`
}

// ListCheckouts retains unknown locations and excludes bare metadata registrations.
func ListCheckouts(ctx context.Context, repo string) ([]CheckoutEntry, error) {
	entries, err := ListWorktrees(ctx, repo)
	if err != nil {
		return nil, err
	}
	info, err := WithEntries(ctx, repo, entries)
	if err != nil {
		return nil, err
	}
	main := info.MainRoot
	if !info.Linked {
		main = info.Root
	}
	out := make([]CheckoutEntry, 0, len(entries))
	for i, entry := range entries {
		// Bare metadata has no checkout HEAD.
		if entry.SHA == "" {
			continue
		}
		path := entry.Path
		if i == 0 {
			path = main
		}
		out = append(out, CheckoutEntry{Path: path, SHA: entry.SHA, Branch: entry.Branch, Primary: i == 0, Locked: entry.Locked, Prunable: entry.Prunable})
	}
	return out, nil
}
