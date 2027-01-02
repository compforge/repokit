// Package navigation queries declaration relationships in a captured CodeGraph.
package navigation

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"slices"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
)

type Position struct {
	analysis.InputRequest
	Components   []string
	Path         string
	Line, Column int
}

func (r Position) Validate() error {
	if !fs.ValidPath(r.Path) || r.Path == "." || r.Line <= 0 || r.Column <= 0 {
		return fmt.Errorf("expected a repository-relative file and positive line and byte column")
	}
	return nil
}

type Declaration struct {
	Snapshot    analysis.SnapshotReport `json:"snapshot"`
	Target      cg.Node                 `json:"target"`
	Diagnostics []cg.Diagnostic         `json:"diagnostics,omitempty"`
}

// +spec=Convert the one-based UTF-8 byte column within its own line. A column past the line cannot select another declaration.
// +link=repo://docs/code.md
func (r Position) symbolRoot(data []byte) (cganalysis.Root, error) {
	start := 0
	for range r.Line - 1 {
		end := bytes.IndexByte(data[start:], '\n')
		if end < 0 {
			return cganalysis.Root{}, fmt.Errorf("line outside %s:%d", r.Path, r.Line)
		}
		start += end + 1
	}
	line, _, _ := bytes.Cut(data[start:], []byte{'\n'})
	if r.Column > len(line) {
		return cganalysis.Root{}, fmt.Errorf("column outside %s:%d:%d", r.Path, r.Line, r.Column)
	}
	return cganalysis.SymbolRoot(r.Path, start+r.Column-1), nil
}

type CallDeclaration struct {
	Declaration
	Remarks  cganalysis.Remarks   `json:"remarks"`
	Coverage *cganalysis.Coverage `json:"coverage,omitempty"`
}

// +spec=Keep input and graph diagnostics separate from resolution remarks even when a lookup fails.
// +link=repo://docs/code.md
func Callable(ctx context.Context, req Position, goal cganalysis.Goal) (report CallDeclaration, graph *cg.Graph, err error) {
	if err := req.Validate(); err != nil {
		return CallDeclaration{}, nil, err
	}
	input, err := analysis.OpenCallInput(ctx, req.InputRequest)
	if err != nil {
		return CallDeclaration{}, nil, err
	}
	defer func() {
		report.Snapshot = input.Report(err)
		if closeErr := input.Close(); err == nil && closeErr != nil {
			graph, err = nil, closeErr
		}
	}()
	session, diagnostics, err := input.Session(ctx, req.Components, req.Path)
	report.Diagnostics = diagnostics
	if err != nil {
		return report, nil, err
	}
	defer session.Release()
	doc, err := input.ReadDocument(ctx, req.Path)
	if err != nil {
		return report, nil, err
	}
	root, err := req.symbolRoot(doc.Content)
	if err != nil {
		return report, nil, err
	}
	graph, result, err := session.Analyze(ctx, cganalysis.Request{Goal: goal, Roots: []cganalysis.Root{root}, Level: cganalysis.O2})
	report.Diagnostics = append(report.Diagnostics, result.Diagnostics...)
	report.Remarks = result.Remarks
	coverage := result.Coverage()
	report.Coverage = &coverage
	if err != nil {
		return report, nil, fmt.Errorf("resolve calls at %s:%d:%d: %w", req.Path, req.Line, req.Column, err)
	}
	if err := input.Verify(ctx); err != nil {
		return report, nil, err
	}
	target, ok := graph.Node(result.SubjectID)
	if !ok {
		return report, nil, fmt.Errorf("missing callable %q in call graph", result.SubjectID)
	}
	report.Target = target
	return report, graph, nil
}

func capture(ctx context.Context, req Position) (Declaration, *analysis.GraphScope, error) {
	if err := req.Validate(); err != nil {
		return Declaration{}, nil, err
	}
	captured, err := analysis.Capture(ctx, req.InputRequest)
	if err != nil {
		return Declaration{}, nil, err
	}
	report := Declaration{Snapshot: captured.Report}
	_, retained := captured.Contents.Files[req.Path]
	_, opaque := captured.Contents.Opaque[req.Path]
	if !retained && !opaque {
		return report, nil, fmt.Errorf("file %q unavailable in selected snapshot", req.Path)
	}
	scope, err := captured.NavigationScope(req.Components, req.Path)
	return report, scope, err
}

func resolveType(ctx context.Context, req Position) (Declaration, *cg.Graph, error) {
	report, scope, err := capture(ctx, req)
	if err != nil {
		return report, nil, err
	}
	result, err := scope.NavigationGraph(ctx)
	if err != nil {
		return report, nil, err
	}
	report.Diagnostics = append(result.InputDiagnostics, result.Report.Gaps()...)
	if _, ok := result.Sources[req.Path]; !ok {
		return report, nil, scope.OmittedDocumentError(req.Path, result.InputDiagnostics)
	}
	target, err := typeAt(result.Graph, req)
	if err != nil {
		return report, nil, err
	}
	report.Target = target
	return report, result.Graph, nil
}

func typeAt(graph *cg.Graph, req Position) (cg.Node, error) {
	var target cg.Node
	for _, n := range graph.Find(req.Path, "", "") {
		if !slices.Contains(typeKinds, n.Kind) {
			continue
		}
		loc := n.NameLocation
		if loc == nil || req.Line < loc.Line || req.Line > loc.EndLine || (req.Line == loc.Line && req.Column < loc.Column) || (req.Line == loc.EndLine && req.Column >= loc.EndColumn) {
			continue
		}
		if target.ID != "" {
			return cg.Node{}, fmt.Errorf("ambiguous declaration at %s:%d:%d", req.Path, req.Line, req.Column)
		}
		target = n
	}
	if target.ID == "" {
		return cg.Node{}, fmt.Errorf("no indexed type declaration name at %s:%d:%d", req.Path, req.Line, req.Column)
	}
	return target, nil
}
