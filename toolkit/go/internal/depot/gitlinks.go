package depot

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/compforge/repokit/toolkit/go/internal/git"
)

// CheckoutRoots enumerates initialized index gitlinks only, without initializing modules.
// Each owner retains its own index, dependency plan and recovery journal.
func CheckoutRoots(ctx context.Context, dir string) ([]string, error) {
	repo, err := git.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	roots := []string{repo.Root}
	for i := 0; i < len(roots); i++ {
		owner := roots[i]
		entries, err := (&git.Repository{Root: owner}).Entries(ctx, "", true)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.Kind != "gitlink" {
				continue
			}
			child := filepath.Join(owner, entry.Path)
			if _, err := os.Lstat(filepath.Join(child, ".git")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			physical, err := filepath.EvalSymlinks(child)
			if err != nil {
				return nil, err
			}
			if physical != child {
				return nil, fmt.Errorf("symlinked gitlink: %s", child)
			}
			sub, err := git.Open(ctx, child)
			if err != nil {
				return nil, err
			}
			if sub.Root != child {
				return nil, fmt.Errorf("invalid gitlink checkout: %s", child)
			}
			roots = append(roots, child)
		}
	}
	return roots, nil
}
