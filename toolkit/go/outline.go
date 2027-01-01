package repokit

import (
	"context"
	"fmt"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/compforge/repokit/toolkit/go/internal/code/navigation"
)

type OutlineTarget = navigation.OutlineTarget
type OutlineEntry = navigation.OutlineEntry
type OutlineReport = navigation.OutlineReport

// CodeOutline reads a file or type outline from the selected repository input.
func CodeOutline(ctx context.Context, input InputRequest, target OutlineTarget) (OutlineReport, error) {
	r, err := navigation.Outline(ctx, input, target)
	return r, errs.Wrap(err, "code.outline_failed", "code.outline", target.Path)
}

// OutlineFromGraph uses the caller's graph and its retained declaration coverage.
func OutlineFromGraph(ctx context.Context, graph *cg.Graph, target OutlineTarget) (OutlineReport, error) {
	if len(target.Components) > 0 {
		return OutlineReport{}, errs.Wrap(fmt.Errorf("select components when building the graph or use CodeOutline"), "code.outline_failed", "code.outline", target.Path)
	}
	r, err := navigation.OutlineFromGraph(ctx, graph, target)
	return r, errs.Wrap(err, "code.outline_failed", "code.outline", target.Path)
}
