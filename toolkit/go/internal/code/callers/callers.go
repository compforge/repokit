// Package callers locates incoming static calls at a declaration's name in a captured repository.
package callers

import (
	"context"
	"fmt"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/code/navigation"
)

type Request = navigation.Position

type Site struct {
	Caller cg.Node     `json:"caller"`
	Call   cg.Relation `json:"call"`
}

type Report struct {
	navigation.CallDeclaration
	Callers []Site `json:"callers"`
}

// +spec=Select by declaration name range in one snapshot. Preserve each incoming Calls edge, including its precision and call site.
// +link=repo://docs/code.md
func Analyze(ctx context.Context, req Request) (Report, error) {
	decl, graph, err := navigation.Callable(ctx, req, cganalysis.Callers)
	report := Report{CallDeclaration: decl}
	if err != nil {
		return report, err
	}
	report.Callers = []Site{}
	for _, edge := range graph.RelationsTo(decl.Target.ID, cg.Calls) {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		caller, ok := graph.Node(edge.Source)
		if !ok {
			return report, fmt.Errorf("missing caller node %s for call %s", edge.Source, edge.ID)
		}
		report.Callers = append(report.Callers, Site{Caller: caller, Call: edge})
	}
	return report, ctx.Err()
}
