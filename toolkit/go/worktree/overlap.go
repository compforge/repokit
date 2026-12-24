package worktree

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	gitworktree "github.com/compforge/repokit/toolkit/go/internal/git/worktree"
	"github.com/compforge/repokit/toolkit/go/state"
)

type OverlapReport struct {
	Worktrees   []OverlapCheckout   `json:"worktrees"`
	Pairs       []OverlapPair       `json:"pairs"`
	Complete    bool                `json:"complete"`
	Diagnostics []OverlapDiagnostic `json:"diagnostics"`
}

type OverlapCheckout struct {
	Name     string `json:"name"`
	Checkout string `json:"checkout"`
	Branch   string `json:"branch"`
	Head     string `json:"head"`
}

type OverlapDiagnostic struct {
	Worktree string `json:"worktree"`
	Base     string `json:"base,omitempty"`
	Code     string `json:"code"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

type OverlapPair struct {
	Left          string              `json:"left"`
	Right         string              `json:"right"`
	Base          string              `json:"base,omitempty"`
	LeftSnapshot  string              `json:"leftSnapshot,omitempty"`
	RightSnapshot string              `json:"rightSnapshot,omitempty"`
	Complete      bool                `json:"complete"`
	Files         []FileOverlap       `json:"files"`
	Dependencies  []DependencyOverlap `json:"dependencies"`
}

type FileOverlap struct {
	Path    string      `json:"path"`
	Hunks   []BaseRange `json:"hunks,omitempty"`
	Symbols []string    `json:"symbols,omitempty"`
}

// BaseRange describes shared lines in the merge base. A zero count identifies a shared insertion point.
type BaseRange struct {
	Start int `json:"start"`
	Count int `json:"count"`
}

type DependencyOverlap struct {
	From           string   `json:"from"`
	Source         string   `json:"source"`
	Affected       string   `json:"affected"`
	Version        string   `json:"version"`
	Confidence     string   `json:"confidence"`
	DependencyPath []string `json:"dependencyPath"`
}

// Overlap compares two named worktrees or all registered pairs without updating either checkout.
// +spec=Compare both working snapshots against one merge base. Intersections are advisory and preserve analysis gaps.
// +link=component://docs/worktrees.md
func Overlap(ctx context.Context, repo string, names ...string) (report OverlapReport, err error) {
	report.Pairs = []OverlapPair{}
	report.Diagnostics = []OverlapDiagnostic{}
	defer func() {
		err = errs.Wrap(err, "worktree.overlap_failed", "worktree.overlap", repo)
		report.Complete = err == nil && len(report.Diagnostics) == 0
		slog.InfoContext(ctx, "Worktree overlap", "repo", repo, "worktrees", len(report.Worktrees), "pairs", len(report.Pairs), "complete", report.Complete, "failed", err != nil)
	}()
	report.Worktrees, err = selectWorktrees(ctx, repo, names)
	if err != nil {
		return report, err
	}
	// A checkout can have different common ancestors with different peers.
	type key struct{ checkout, base string }
	cache := make(map[key]*overlapIndex)
	capture := func(w OverlapCheckout, base string) *overlapIndex {
		k := key{w.Checkout, base}
		if index, ok := cache[k]; ok {
			return index
		}
		result, e := analysis.Analyze(ctx, analysis.Request{Repository: w.Checkout, Base: base})
		if e != nil {
			report.Diagnostics = append(report.Diagnostics, OverlapDiagnostic{Worktree: w.Name, Base: base, Code: "worktree.analysis_failed", Message: e.Error()})
			cache[k] = nil
			return nil
		}
		for _, d := range result.Diagnostics {
			report.Diagnostics = append(report.Diagnostics, OverlapDiagnostic{Worktree: w.Name, Base: base, Code: d.Code, Path: d.Path, Message: d.Message})
		}
		index := indexOverlap(result)
		cache[k] = index
		return index
	}
	for i, a := range report.Worktrees {
		for _, b := range report.Worktrees[i+1:] {
			if err = ctx.Err(); err != nil {
				return report, err
			}
			pair := OverlapPair{Left: a.Name, Right: b.Name, Base: a.Head, Files: []FileOverlap{}, Dependencies: []DependencyOverlap{}}
			if a.Head != b.Head {
				base, e := process.MergeBaseBetween(ctx, repo, a.Head, b.Head)
				if e != nil {
					report.Diagnostics = append(report.Diagnostics, OverlapDiagnostic{Worktree: a.Name, Code: "worktree.merge_base", Message: fmt.Sprintf("no unique merge base with %s: %v", b.Name, e)})
					pair.Base = ""
					report.Pairs = append(report.Pairs, pair)
					continue
				}
				pair.Base = base
			}
			left, right := capture(a, pair.Base), capture(b, pair.Base)
			if left != nil && right != nil {
				pair.compare(left, right)
			}
			report.Pairs = append(report.Pairs, pair)
		}
	}
	return report, ctx.Err()
}

func selectWorktrees(ctx context.Context, repo string, names []string) ([]OverlapCheckout, error) {
	if repo == "" || (len(names) != 0 && len(names) != 2) || len(names) == 2 && names[0] == names[1] {
		return nil, &errs.Error{Code: "worktree.invalid_argument", Message: "provide a repository and either two distinct worktree names or no names"}
	}
	entries, err := state.ListCheckouts(ctx, repo)
	if err != nil {
		return nil, err
	}
	info, err := gitworktree.Local(ctx, repo)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, e := range entries {
		if !e.Primary {
			counts[filepath.Base(e.Path)]++
		}
	}
	selected := []OverlapCheckout{}
	for _, e := range entries {
		name := filepath.Base(e.Path)
		if e.Primary {
			name = "primary"
		} else if name == "primary" || counts[name] > 1 {
			name = e.Path
		}
		if len(names) > 0 && !slices.Contains(names, name) {
			continue
		}
		// A missing nested checkout can otherwise resolve to its enclosing repository.
		if e.Prunable || e.Path == "" {
			return nil, &errs.Error{Code: "worktree.overlap_checkout", Subject: name, Message: "registered checkout is unavailable"}
		}
		local, err := gitworktree.Local(ctx, e.Path)
		if err != nil {
			return nil, err
		}
		if local.Root != e.Path || local.CommonDir != info.CommonDir {
			return nil, &errs.Error{Code: "worktree.overlap_checkout", Subject: name, Message: "checkout does not match the registered clone"}
		}
		selected = append(selected, OverlapCheckout{Name: name, Checkout: e.Path, Branch: e.Branch, Head: e.SHA})
	}
	if len(names) == 2 {
		if len(selected) != 2 {
			return nil, &errs.Error{Code: "worktree.overlap_checkout", Message: fmt.Sprintf("expected two registered worktrees matching %q", names)}
		}
		if selected[0].Name != names[0] {
			slices.Reverse(selected)
		}
	}
	return selected, nil
}
