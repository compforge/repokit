// Package depot owns shared Bin identity and receipt evidence for preparation and reclamation.
package depot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git/process/command"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/compforge/repokit/toolkit/go/internal/git"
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

// Resources uses the same declared Depot Bins as preparation. Ownership is independent
// of freshness. Node installations and build outputs may also qualify by convention.
func Resources(ctx context.Context, root string) ([]Resource, error) {
	repo, err := git.Open(ctx, root)
	if err != nil {
		return nil, err
	}
	files, err := repo.Catalog(ctx, "", false, project.NeedsContent)
	if err != nil {
		return nil, err
	}
	layout, err := project.Load(files, "")
	if err != nil {
		return nil, err
	}
	matcher, err := cleanupTags()
	if err != nil {
		return nil, err
	}
	paths := map[string]codegraph.Tag{}
	conventional := map[string]bool{}
	for _, binding := range layout.Components {
		if _, node := files[path.Join(binding.Root, "package.json")]; node {
			entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(binding.Root)))
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				name := path.Join(binding.Root, entry.Name())
				tags := matcher.Match(name)
				switch {
				case slices.Contains(tags, codegraph.BuildOutputTag) && entry.Name() == "dist":
					paths[name] = codegraph.BuildOutputTag
					conventional[name] = true
				case slices.Contains(tags, codegraph.DependencyTag) && entry.Name() == "node_modules":
					// A dependency must also be a Bin declared at this installation root.
					conventional[name] = lockedNode(files, binding.Root)
				}
			}
		}
		if binding.Depot == nil {
			continue
		}
		for _, bin := range binding.Depot.Bins {
			if bin.Kind == "dependencies" {
				paths[bin.Path] = codegraph.DependencyTag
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
