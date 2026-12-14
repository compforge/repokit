package validation

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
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

// Ordinary documentation gaps do not invalidate source/test selection. A resource
// with another role (e.g. a test fixture or configuration file) still needs coverage.
func documentationGaps(report *analysis.Report) map[string]bool {
	gaps := make(map[string]bool)
	for _, d := range report.Diagnostics {
		if d.Code == "impact_uncertain" && d.Reason == "unsupported_resource_change" &&
			slices.Equal(project.FileTags(cg.Document{Path: d.Path}), []cg.Tag{cg.DocumentationTag}) {
			gaps[d.Path+": "+d.Message] = true
		}
	}
	return gaps
}

func firstValidationGap(documentation map[string]bool, groups ...[]string) string {
	for _, reasons := range groups {
		for _, reason := range reasons {
			if !documentation[reason] {
				return reason
			}
		}
	}
	return ""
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
	report     *analysis.Report
	components []project.ComponentImpact
	gaps       []string
	fallback   string
}

// +spec=Use the cheapest comparison that satisfies all runnable checks. Explicit leaf Component builds are unconditional.
// +link=component://docs/validation.md
func selectChanges(ctx context.Context, req ValidationRequest, targets []checkTarget, snapshot analysis.SnapshotReport, auto bool, phases *phaseRecorder) (changeSelection, error) {
	if r := req.Impact; r != nil {
		return changeSelection{report: r, components: r.Components, gaps: r.Unowned.FallbackReasons}, nil
	}
	if !auto && req.Base == "" {
		return changeSelection{}, nil
	}
	var diff, graph bool
	for _, t := range targets {
		if t.target == "" || t.missingSelector() != "" {
			continue
		}
		switch t.check {
		case "test", "format":
			graph = true
		case "lint":
			diff = true
		case "build":
			if req.Components == nil {
				diff = true
			}
		}
	}
	if !diff && !graph {
		slog.DebugContext(ctx, "validation comparison unnecessary", "checks", len(targets))
		return changeSelection{}, nil
	}
	base := req.Base
	if auto {
		phases.start("planning.base")
		var err error
		base, err = automaticBase(ctx, req.Repository, req.Home)
		if err != nil {
			if ctx.Err() != nil {
				return changeSelection{}, ctx.Err()
			}
			return changeSelection{fallback: "automatic baseline unavailable: " + err.Error()}, nil
		}
	}
	request := analysis.Request{Repository: snapshot.Checkout, Base: base, ChangedFiles: req.ChangedFiles}
	var err error
	if graph {
		phases.start("planning.impact")
		var r analysis.Report
		r, err = analysis.Analyze(ctx, request)
		if err == nil && (r.Snapshot != snapshot.Snapshot || r.Checkout != snapshot.Checkout || r.Input != "working_tree") {
			err = errors.New("contents changed during impact analysis")
		}
		if err == nil {
			return changeSelection{report: &r, components: r.Components, gaps: r.Unowned.FallbackReasons}, nil
		}
	} else {
		phases.start("planning.diff")
		var components []project.ComponentImpact
		components, err = analysis.ChangedComponents(ctx, request, snapshot.Snapshot)
		if err == nil {
			return changeSelection{components: components}, nil
		}
	}
	if !auto || ctx.Err() != nil {
		return changeSelection{}, err
	}
	return changeSelection{fallback: "automatic change analysis unavailable: " + err.Error()}, nil
}
