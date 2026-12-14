package analysis

import (
	"context"
	"slices"

	"github.com/compforge/go-stdx/timeline"
	"github.com/compforge/repokit/toolkit/go/internal/fragments"
	"github.com/compforge/repokit/toolkit/go/internal/observation"
)

type FragmentReport struct {
	DiffReport
	Fragments []fragments.Fragment `json:"fragments"`
}

// SplitDiff reuses the selected source versions and retains all capture gaps.
// +spec=Every selected edit is covered exactly once, including edits without a declaration.
// +link=repo://docs/fragments.md
func SplitDiff(ctx context.Context, input DiffReport) (report FragmentReport, err error) {
	ref, _ := timeline.StageFromContext(ctx)
	ctx, stage := observation.Begin(ctx, ref.TimelineID, "diff.fragments", timeline.WithParent(ref.StageID))
	defer func() { stage.End(err) }()
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report = FragmentReport{DiffReport: input, Fragments: []fragments.Fragment{}}
	report.Diagnostics = slices.Clone(input.Diagnostics)
	for _, ch := range input.Changes {
		fs, err := fragments.Split(ctx, ch)
		if err != nil {
			return FragmentReport{}, err
		}
		report.Fragments = append(report.Fragments, fs...)
		for _, f := range fs {
			for _, gap := range f.Gaps {
				report.Diagnostics = append(report.Diagnostics, DiffDiagnostic{Code: "source_gap", Path: f.Path, Message: gap})
			}
		}
	}
	report.Complete = input.Complete && len(report.Diagnostics) == 0
	return report, nil
}
