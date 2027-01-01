package dead

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/repokit/toolkit/go/internal/analysis"
)

// +spec=`Diff entry nodes and both graphs use the exact retained comparison snapshots`
func captureDeadcode(ctx context.Context, req Request) (before, after *analysis.GraphScope, scope Scope, renames map[string]string, err error) {
	scope = Scope{Kind: "repository", Files: slices.Clone(req.Files), ChangedFiles: []string{}, Complete: true, Diagnostics: []analysis.Diagnostic{}}
	if scope.Files == nil {
		scope.Files = []string{}
	}
	if req.Files != nil {
		scope.Kind = "files"
	}
	var previous, current *analysis.CapturedSnapshot
	var comparison analysis.DiffReport
	if req.Base == "" {
		current, err = analysis.Capture(ctx, req.InputRequest)
	} else {
		comparison, previous, current, err = analysis.CaptureDiffSnapshots(ctx, analysis.Request{Repository: req.Repository, Base: req.Base, Head: req.Head, Staged: req.Staged})
	}
	if err != nil {
		return
	}
	after, err = current.GraphScope(ctx, req.Components)
	if err != nil {
		return
	}
	if previous != nil {
		before, err = previous.GraphScope(ctx, req.Components)
		if err != nil {
			err = fmt.Errorf("before graph: %w", err)
			return
		}
		scope.Kind = "diff"
		scope.Complete = comparison.Complete
		for _, d := range comparison.Diagnostics {
			scope.Diagnostics = append(scope.Diagnostics, analysis.Diagnostic{Code: d.Code, Message: d.Message, Path: d.Path})
		}
		renames = map[string]string{}
		for _, change := range comparison.Changes {
			inBefore := !change.IsNew && before.Contains(change.OldPath)
			inAfter := !change.IsDeleted && after.Contains(change.NewPath)
			if change.IsRenamed && inBefore && inAfter {
				renames[change.OldPath] = change.NewPath
			}
			// Removed documents are still seeds in the before graph.
			if inBefore {
				scope.ChangedFiles = append(scope.ChangedFiles, change.OldPath)
			}
			if inAfter {
				scope.ChangedFiles = append(scope.ChangedFiles, change.NewPath)
			}
		}
		slices.Sort(scope.ChangedFiles)
		scope.ChangedFiles = slices.Compact(scope.ChangedFiles)
	}
	for _, file := range req.Files {
		if err = after.CheckPath(file); err != nil {
			return
		}
		if _, ok := after.Contents.Files[file]; !ok {
			err = fmt.Errorf("candidate file %q is not a captured text document", file)
			return
		}
	}
	return
}
