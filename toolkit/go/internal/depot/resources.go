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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
	"github.com/compforge/repokit/toolkit/go/internal/project"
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

type Resource struct {
	Path        string
	Reclaimable bool
}

// Use project-local ignore rules. A global Git exclude or a negative rule
// does not designate a recoverable output in this checkout.
func projectIgnored(ctx context.Context, root, name string) (bool, error) {
	result := command.Run(ctx, root, 5*time.Second, "check-ignore", "-v", "--", name)
	if result.ExitCode == 1 && ctx.Err() == nil {
		return false, nil
	}
	if result.Err != nil {
		return false, result.Err
	}
	// Only a .gitignore in an ancestor of the actual directory can own this rule.
	header, _, ok := strings.Cut(result.Stdout, "\t")
	if !ok {
		return false, fmt.Errorf("invalid check-ignore result for %q", name)
	}
	for parent := path.Dir(name); ; parent = path.Dir(parent) {
		if rest, ok := strings.CutPrefix(header, path.Join(parent, ".gitignore")+":"); ok {
			line, pattern, ok := strings.Cut(rest, ":")
			if _, err := strconv.Atoi(line); ok && err == nil {
				return !strings.HasPrefix(pattern, "!"), nil
			}
		}
		if parent == "." {
			return false, nil
		}
	}
}

// A receipt-free Node installation can be recreated using the manager selected
// by its manifest and lockfile. Ambiguous lockfile ecosystems do not qualify.
func lockedNode(files map[string][]byte, root string) bool {
	var metadata struct {
		PackageManager string `json:"packageManager"`
	}
	if err := json.Unmarshal(files[path.Join(root, "package.json")], &metadata); err != nil {
		return false
	}
	manager, _, _ := strings.Cut(metadata.PackageManager, "@")
	matches := 0
	for candidate, names := range project.NodeLockfiles() {
		if manager != "" && manager != candidate {
			continue
		}
		for _, name := range names {
			if _, ok := files[path.Join(root, name)]; ok {
				matches++
				break
			}
		}
	}
	return matches == 1
}

var cleanupTags = sync.OnceValues(func() (*codegraph.TagMatcher, error) {
	return codegraph.NewTagMatcher(nil)
})

// CheckoutBins contains physical candidates, relative to the checkout that owns them.
type CheckoutBins struct {
	Root         string
	GitDir       string
	Enclosing    []string
	outputs      []string
	dependencies map[string]bool
}

func (bins CheckoutBins) HasCandidates() bool {
	return len(bins.outputs) > 0 || len(bins.dependencies) > 0
}

// Discover walks directories once, pruning Bin contents. A nested checkout resets
// path tags at its root. Linked worktrees have their own retention policy.
// +spec=Bin discovery is independent of gitlink registration and source-file count.
func Discover(ctx context.Context, root string) ([]CheckoutBins, error) {
	matcher, err := cleanupTags()
	if err != nil {
		return nil, err
	}
	result := []CheckoutBins{{Root: root}}
	for i := 0; i < len(result); i++ {
		bins := result[i]
		owner := bins.Root
		bins.dependencies = map[string]bool{}
		err := fs.WalkDir(os.DirFS(owner), ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if name == "." || (!entry.IsDir() && entry.Name() != "node_modules" && entry.Name() != ".venv") {
				return nil
			}
			tags := matcher.Match(name)
			if slices.Contains(tags, codegraph.ToolingTag) || slices.Contains(tags, codegraph.CacheTag) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				full := filepath.Join(owner, name)
				if _, err := os.Lstat(filepath.Join(full, ".git")); err == nil {
					info, err := worktree.Local(ctx, full)
					if err != nil {
						return err
					}
					if info.Root != full {
						return fmt.Errorf("invalid nested checkout: %s", full)
					}
					if !info.Linked {
						result = append(result, CheckoutBins{Root: full, GitDir: info.GitDir, Enclosing: append(slices.Clone(bins.Enclosing), owner)})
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
			}
			if slices.Contains(tags, codegraph.DependencyTag) {
				bins.dependencies[name] = true
			} else if entry.IsDir() && slices.Contains(tags, codegraph.BuildOutputTag) {
				bins.outputs = append(bins.outputs, name)
			} else {
				return nil
			}
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("discover Bins in %s: %w", owner, err)
		}
		result[i] = bins
	}
	return result, nil
}

// Only dependency declarations require Git-visible project metadata. Reading a
// catalog restricted to these filenames preserves workspace and lockfile rules.
func dependencyMetadata(ctx context.Context, root string) (map[string][]byte, error) {
	names := []string{"package.json", "pyproject.toml", "pnpm-workspace.yaml", ".yarnrc.yml", ".pnp.cjs", "uv.lock"}
	for _, locks := range project.NodeLockfiles() {
		names = append(names, locks...)
	}
	slices.Sort(names)
	for i, name := range names {
		names[i] = ":(glob)**/" + name
	}
	return (&git.Repository{Root: root}).Catalog(ctx, "", false, project.NeedsContent, names...)
}

// Resources verifies the observed candidates under the owner's preparation lease.
func Resources(ctx context.Context, bins CheckoutBins) ([]Resource, error) {
	root := bins.Root
	paths := map[string]codegraph.Tag{}
	conventional := map[string]bool{}
	for _, name := range bins.outputs {
		paths[name] = codegraph.BuildOutputTag
		conventional[name] = true
	}
	var files map[string][]byte
	var layout project.Layout
	if len(bins.dependencies) != 0 {
		var err error
		files, err = dependencyMetadata(ctx, root)
		if err != nil {
			return nil, err
		}
		layout, err = project.Load(files, "")
		if err != nil {
			return nil, err
		}
	}
	for _, binding := range layout.Components {
		if binding.Depot == nil {
			continue
		}
		for _, bin := range binding.Depot.Bins {
			if bin.Kind == "dependencies" && bins.dependencies[bin.Path] {
				paths[bin.Path] = codegraph.DependencyTag
				if path.Base(bin.Path) == "node_modules" {
					conventional[bin.Path] = lockedNode(files, path.Dir(bin.Path))
				}
			}
		}
	}
	names := []string{}
	for path := range paths {
		names = append(names, path)
	}
	slices.Sort(names)
	result := []Resource{}
	for _, name := range names {
		directory := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		dependency := paths[name] == codegraph.DependencyTag
		if !info.IsDir() {
			if dependency {
				return nil, fmt.Errorf("unsafe dependency path: %s", name)
			}
			continue
		}
		reclaimable := false
		if dependency {
			receipt, err := ReadReceipt(directory)
			if err != nil {
				return nil, err
			}
			reclaimable = receipt != nil
		}
		if !reclaimable && conventional[name] {
			reclaimable, err = projectIgnored(ctx, root, name)
			if err != nil {
				return nil, err
			}
		}
		if dependency || reclaimable {
			result = append(result, Resource{Path: directory, Reclaimable: reclaimable})
		}
	}
	return result, nil
}
