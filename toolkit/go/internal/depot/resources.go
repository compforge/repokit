// Package depot owns shared Bin identity and receipt evidence for preparation and reclamation.
package depot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
)

var ErrUnsafeReceipt = errors.New("unsafe dependency receipt")
var ErrInvalidReceipt = errors.New("invalid dependency receipt")

const ReceiptName = ".repokit-dependencies.json"

type Receipt struct {
	Manager     string `json:"manager"`
	Fingerprint string `json:"fingerprint"`
	Generation  string `json:"generation"`
}

// ReadReceipt separates absent ownership evidence from corrupt or unsafe evidence.
func ReadReceipt(directory string) (*Receipt, error) {
	file := filepath.Join(directory, ReceiptName)
	data, err := ReadReceiptBytes(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipt Receipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidReceipt, file)
	}
	if receipt.Manager == "" || receipt.Fingerprint == "" {
		return nil, fmt.Errorf("%w: %s", ErrInvalidReceipt, file)
	}
	return &receipt, nil
}

// ReadReceiptBytes preserves the original evidence and applies the receipt type and size limits.
func ReadReceiptBytes(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return nil, fmt.Errorf("%w: %s", ErrUnsafeReceipt, file)
	}
	stream, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	data, err := io.ReadAll(io.LimitReader(stream, 2<<20+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 2<<20 {
		return nil, fmt.Errorf("%w: %s", ErrUnsafeReceipt, file)
	}
	return data, nil
}

var directoryTags = sync.OnceValues(func() (*codegraph.TagMatcher, error) {
	return codegraph.NewTagMatcher(nil)
})

// CheckoutBins contains physical candidates, relative to the checkout that owns them.
type CheckoutBins struct {
	Root      string
	GitDir    string
	Enclosing []string
	Kinds     map[string]string
}

// Discover walks directories once, pruning Bin contents. A nested checkout resets
// path tags at its root. Linked worktrees have their own retention policy.
// +spec=Bin discovery is independent of gitlink registration and source-file count.
func Discover(ctx context.Context, root string) ([]CheckoutBins, error) {
	result := []CheckoutBins{{Root: root}}
	for i := 0; i < len(result); i++ {
		bins := result[i]
		kinds, err := discoverDirectories(ctx, bins.Root, func(full string) error {
			info, err := worktree.Local(ctx, full)
			if err != nil {
				return err
			}
			if info.Root != full {
				return fmt.Errorf("invalid nested checkout: %s", full)
			}
			if !info.Linked {
				result = append(result, CheckoutBins{Root: full, GitDir: info.GitDir, Enclosing: append(slices.Clone(bins.Enclosing), bins.Root)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		result[i].Kinds = kinds
	}
	return result, nil
}

// CheckoutDirectories identifies physical Bins within this checkout, pruning nested repositories.
func CheckoutDirectories(ctx context.Context, root string) (map[string]string, error) {
	return discoverDirectories(ctx, root, nil)
}

func discoverDirectories(ctx context.Context, owner string, nested func(string) error) (map[string]string, error) {
	matcher, err := directoryTags()
	if err != nil {
		return nil, err
	}
	kinds := make(map[string]string)
	var lookupErr error
	directoryMatcher := matcher.WithLookup(func(name string) codegraph.NodeKind {
		info, err := os.Lstat(filepath.Join(owner, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			if lookupErr == nil {
				lookupErr = err
			}
			return ""
		}
		if info.IsDir() {
			return codegraph.DirectoryNodeKind
		}
		if info.Mode().IsRegular() {
			return codegraph.DocumentNodeKind
		}
		return ""
	})
	err = fs.WalkDir(os.DirFS(owner), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." || !entry.IsDir() {
			return nil
		}
		tags := directoryMatcher.DirectoryTags(name)
		if lookupErr != nil {
			return lookupErr
		}
		if slices.Contains(tags, codegraph.ToolingTag) || slices.Contains(tags, codegraph.CacheTag) {
			return fs.SkipDir
		}
		full := filepath.Join(owner, name)
		if _, err := os.Lstat(filepath.Join(full, ".git")); err == nil {
			if nested != nil {
				if err := nested(full); err != nil {
					return err
				}
			}
			return fs.SkipDir
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if database, err := git.HasObjectDatabase(full); err != nil {
			return err
		} else if database {
			return fs.SkipDir
		}
		// +spec=Dependency and build-output directory tags establish Bin identity independently of installation receipts and project metadata.
		switch {
		case slices.Contains(tags, codegraph.DependencyTag):
			kinds[name] = "dependencies"
			return fs.SkipDir
		case slices.Contains(tags, codegraph.BuildOutputTag):
			kinds[name] = "output"
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("discover Bins in %s: %w", owner, err)
	}
	return kinds, nil
}
