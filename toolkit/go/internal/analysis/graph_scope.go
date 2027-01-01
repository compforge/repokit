package analysis

import (
	"context"
	"fmt"
	"slices"

	shared "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// GraphScope keeps ownership on the full snapshot even when only a subset
// of its components contributes graph material.
// +link=repo://docs/code.md
type GraphScope struct {
	*CapturedSnapshot
	componentScope
}

type componentScope struct {
	full  project.Repository
	roots []string
}

func (c *CapturedSnapshot) GraphScope(ctx context.Context, roots []string) (*GraphScope, error) {
	repo := &git.Repository{Root: c.Report.Checkout}
	origin, err := repo.Origin(ctx)
	if err != nil {
		return nil, err
	}
	full, err := project.Load(c.Contents.Files, origin)
	if err != nil {
		return nil, err
	}
	selection, err := selectComponents(full, roots)
	if err != nil {
		return nil, err
	}
	return &GraphScope{c, selection}, nil
}

func (c *CapturedSnapshot) NavigationScope(roots []string, path string) (*GraphScope, error) {
	selection, err := navigationScope(c.Contents.Files, roots, path)
	if err != nil {
		return nil, err
	}
	return &GraphScope{c, selection}, nil
}

// Navigation needs only the layout markers. Pinned inputs reuse the retained
// snapshot. A live file outline can still read a single source document.
func NavigationGraphFromSource(ctx context.Context, req InputRequest, roots []string, path string, opts GraphOptions) (*GraphResult, error) {
	repo, err := git.Open(ctx, req.Repository)
	if err != nil {
		return nil, err
	}
	req.Repository = repo.Root
	source, err := OpenGraphSource(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(roots) > 0 {
		var files map[string][]byte
		if retained, ok := source.(*retainedGraphSource); ok {
			files = retained.contents.Files
		} else {
			files, err = repo.Catalog(ctx, "", false, func(string) bool { return false })
			if err != nil {
				return nil, err
			}
		}
		selection, err := navigationScope(files, roots, path)
		if err != nil {
			return nil, err
		}
		opts = selection.restrict(opts)
	}
	return GraphFromSource(ctx, source, opts)
}

func navigationScope(files map[string][]byte, roots []string, path string) (componentScope, error) {
	if len(roots) == 0 {
		return componentScope{}, nil
	}
	scope, err := selectComponents(project.ComponentLayout(files), roots)
	if err != nil {
		return componentScope{}, err
	}
	return scope, scope.CheckPath(path)
}

func selectComponents(full project.Repository, roots []string) (componentScope, error) {
	roots = slices.Compact(slices.Sorted(slices.Values(roots)))
	for _, root := range roots {
		if owner := full.Owner(root); owner == nil || owner.Root != root {
			return componentScope{}, fmt.Errorf("unknown Component %q", root)
		}
	}
	return componentScope{full: full, roots: roots}, nil
}

func (s componentScope) repository() project.Repository {
	layout := s.full
	if len(s.roots) > 0 {
		layout.Components = nil
		for _, c := range s.full.Components {
			if slices.Contains(s.roots, c.Root) {
				layout.Components = append(layout.Components, c)
			}
		}
	}
	return layout
}

func (s componentScope) Contains(path string) bool {
	if len(s.roots) == 0 {
		return true
	}
	owner := s.full.Owner(path)
	return owner != nil && slices.Contains(s.roots, owner.Root)
}

func (s componentScope) CheckPath(path string) error {
	if !s.Contains(path) {
		return fmt.Errorf("file %q is outside selected Components %q", path, s.roots)
	}
	return nil
}

// +spec=Intersect the command's file selection with deepest ownership before charging document and byte budgets.
// +link=repo://docs/code.md
func (s componentScope) restrict(opts GraphOptions) GraphOptions {
	if len(s.roots) == 0 {
		return opts
	}
	selectFile := opts.Select
	opts.Select = func(name string, tags []shared.Tag) bool {
		return (name == project.TypeScriptDeclarationsPath || s.Contains(name)) && (selectFile == nil || selectFile(name, tags))
	}
	return opts
}

func (s *GraphScope) buildGraph(ctx context.Context, opts GraphOptions) (*GraphResult, error) {
	source, err := newRetainedGraphSource(s.Report.Snapshot, s.Contents)
	if err != nil {
		return nil, err
	}
	return GraphFromSource(ctx, source, s.restrict(opts))
}
