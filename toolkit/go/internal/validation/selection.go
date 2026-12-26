package validation

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/action"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

type actionPlanner struct {
	checkout           string
	layout             project.Repository
	selection          changeSelection
	mode               string
	explicitComponents bool
	tags               []string
	workers            map[string]int
}

// +spec=Only the caller's selected owners can reach an action. Graph evidence narrows tests inside that boundary.
// +link=repo://docs/validation.md
func (p actionPlanner) plan(ctx context.Context, t checkTarget, files []string) (CheckSpec, error) {
	selection := p.selection
	root := t.component.Root
	spec := CheckSpec{InputVersion: 5, Check: t.check, RequestedComponents: []string{root}, Command: []string{}, Files: []string{}}
	omit := func(decision, reason string) (CheckSpec, error) {
		spec.Decision, spec.Reason = decision, reason
		slog.DebugContext(ctx, "Component Action omitted", "component", root, "action", t.check, "decision", decision, "reason", reason)
		return spec, nil
	}
	if t.contract.Problem != "" {
		return omit("unavailable", t.contract.Problem)
	}
	if t.target == "" {
		return omit("skipped", t.missingReason())
	}
	incremental := p.mode == "changes"
	if incremental && !(p.explicitComponents && t.check == "build") {
		if reason := t.missingSelector(); reason != "" {
			return omit("skipped", reason)
		}
		if selection.fallback != "" {
			return omit("unavailable", selection.fallback)
		}
		changes := selection.owners[root]
		if changes == nil {
			return spec, fmt.Errorf("impact missing current Component %q", root)
		}
		if changes.ChangedFiles == nil || changes.AffectedFileCounts == nil {
			return spec, fmt.Errorf("missing change evidence for Component %q", root)
		}
		if len(changes.ChangedFiles) == 0 {
			return omit("skipped", "Component has no direct changes")
		}
		for _, count := range changes.AffectedFileCounts {
			if count < 0 {
				return spec, fmt.Errorf("impact counts must be non-negative")
			}
		}
		if t.check != "build" && !slices.ContainsFunc(p.tags, func(tag string) bool {
			return changes.AffectedFileCounts[cg.Tag(tag)] > 0 || t.check == "test" && tag == "test"
		}) {
			return omit("skipped", "no selected validation tags")
		}
		switch t.check {
		case "lint", "format":
			files = changes.ChangedSourceFiles
			if files == nil {
				return spec, fmt.Errorf("missing changedSourceFiles for Component %q", root)
			}
			if len(files) == 0 {
				return omit("skipped", "no changed source or test files")
			}
		case "test":
			files = changes.RecommendedTests
			if files == nil {
				return spec, fmt.Errorf("missing recommendedTests for Component %q", root)
			}
			if len(files) == 0 {
				return omit("skipped", "no directly matched test files")
			}
		}
	}
	variable := strings.ToUpper(t.check) + "_FILES"
	if t.check == "format" && !t.contract.Variables[variable] {
		variable = "LINT_FILES"
	}
	local, reason := validationFiles(p.checkout, root, p.layout, files)
	if incremental && t.check == "test" && reason != "" {
		return omit("skipped", reason)
	}
	spec.Decision, spec.Scope, spec.Reason = "selected", "full", "full Component check"
	if len(files) > 0 {
		switch {
		case reason != "":
			spec.Reason = reason + "; canonical full check"
		case !t.contract.Variables[variable]:
			spec.Reason = variable + " contract missing; canonical full check"
		default:
			spec.Scope, spec.Files, spec.Reason = "focused", local, "selected files under Makefile "+variable+" contract"
		}
	}
	if incremental && t.check == "test" && t.contract.Variables["TEST_SYMBOLS"] {
		spec.Symbols = testSymbols(selection.report, root, spec.Files)
	}
	spec.Command = action.MakeCommand(t.contract, t.target, variable, spec, p.workers[t.check])
	return spec, nil
}
