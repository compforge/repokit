package validation

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/git/process"
	"github.com/compforge/repokit/toolkit/go/internal/git/worktree"
	"github.com/compforge/repokit/toolkit/go/internal/project"
	"github.com/compforge/repokit/toolkit/go/state"
)

// +spec=Automatic validation includes branch commits and working-tree edits against a locally known target.
func automaticBase(ctx context.Context, repo, home string) (string, error) {
	info, err := worktree.Local(ctx, repo)
	if err != nil {
		return "", err
	}
	ref, _, err := git.NewReader(ctx, info).AttachedHead(ctx)
	if err != nil {
		return "", err
	}
	branch, attached := strings.CutPrefix(ref, "refs/heads/")
	if !attached {
		return "", errors.New("HEAD is not attached to a local branch")
	}
	creation, err := state.LoadBranchCreation(ctx, info.Root, branch, home)
	if err != nil {
		return "", err
	}
	target := "refs/remotes/origin/HEAD"
	if creation != nil {
		target = creation.BaseCommit
		if creation.Remote != "" {
			target = "refs/remotes/" + creation.Remote + "/" + creation.BaseRef
		}
	}
	return process.MergeBase(ctx, info.Root, target)
}

// +spec=Incremental lint and test require their own file selector before planning a comparison.
// +link=repo://docs/validation.md#选择检查范围
func (t checkTarget) missingSelector() string {
	switch t.check {
	case "lint":
		if !t.contract.Variables["LINT_FILES"] {
			return "Makefile does not reference LINT_FILES; use --full to run lint"
		}
	case "test":
		if !t.contract.Variables["TEST_FILES"] {
			return "Makefile does not reference TEST_FILES; use --full to run tests"
		}
	}
	return ""
}

type changeSelection struct {
	report   *analysis.Report
	changes  *analysis.ComponentChanges
	owners   map[string]*project.ComponentImpact
	fallback string
}

func componentSelection(components []project.ComponentImpact, report *analysis.Report) changeSelection {
	changes := analysis.CategorizeComponents(components, report != nil)
	selection := changeSelection{report: report, changes: &changes, owners: map[string]*project.ComponentImpact{}}
	for i := range components {
		c := &components[i]
		if c.Snapshot == "after" {
			selection.owners[c.Root] = c
		}
	}
	return selection
}

// +spec=Check local capabilities first, then diff ownership, then request test evidence only for a changed runnable owner.
// +link=component://docs/validation.md
func selectChanges(ctx context.Context, req ValidationRequest, targets []checkTarget, snapshot analysis.SnapshotReport, auto bool, phases *phaseRecorder) (changeSelection, error) {
	if r := req.Impact; r != nil {
		return componentSelection(r.Components, r), nil
	}
	if !auto && req.Base == "" {
		return changeSelection{}, nil
	}
	needed := false
	tests := map[string]bool{}
	for _, t := range targets {
		if t.target == "" || t.missingSelector() != "" || t.check == "build" && req.Components != nil {
			continue
		}
		needed = true
		if t.check == "test" {
			tests[t.component.Root] = true
		}
	}
	if !needed {
		return changeSelection{}, nil
	}
	failed := func(reason string, err error) (changeSelection, error) {
		if ctx.Err() != nil {
			return changeSelection{}, ctx.Err()
		}
		if !auto {
			return changeSelection{}, err
		}
		return changeSelection{fallback: reason + ": " + err.Error()}, nil
	}
	base := req.Base
	if auto {
		phases.start("planning.base")
		var err error
		base, err = automaticBase(ctx, req.Repository, req.Home)
		if err != nil {
			return failed("automatic baseline unavailable", err)
		}
	}
	phases.start("planning.diff")
	d, err := analysis.CompareComponents(ctx, analysis.Request{Repository: snapshot.Checkout, Base: base, ChangedFiles: req.ChangedFiles}, snapshot.Snapshot)
	if err != nil {
		return failed("automatic change analysis unavailable", err)
	}
	selected := componentSelection(d.Components, nil)
	slog.DebugContext(ctx, "validation direct owners selected", "roots", selected.changes.Direct, "removed", selected.changes.Removed)
	for _, root := range selected.changes.Direct {
		if !tests[root] {
			continue
		}
		phases.start("planning.impact")
		r, err := d.Analyze(ctx)
		if err != nil {
			return failed("automatic change analysis unavailable", err)
		}
		for _, diag := range r.Diagnostics {
			if diag.Code == "snapshot_changed" {
				return failed("automatic change analysis unavailable", errors.New(diag.Message))
			}
		}
		return componentSelection(r.Components, &r), nil
	}
	if err := d.Verify(ctx); err != nil {
		return failed("automatic change analysis unavailable", err)
	}
	return selected, nil
}
