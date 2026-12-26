package analysis

import (
	"context"
	"errors"
	"fmt"
	"time"

	shared "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/semantics/nodejs"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
	"github.com/compforge/repokit/toolkit/go/internal/analysis/tsenv"
	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// GraphSnapshot retains the source bytes behind a published graph. The viewer
// consumes shared graph facts directly, without the impact-specific projection.
// +spec=`Graph nodes, relations and displayed source belong to one captured snapshot`
type GraphSnapshot struct {
	project.Repository
	TypeScript            []tsenv.Report        `json:"typeScript,omitempty"`
	SymbolIDs             []string              `json:"symbolIds"`
	DocumentDependencies  []shared.Relation     `json:"documentDependencies"`
	DirectoryDependencies []shared.Relation     `json:"directoryDependencies"`
	ComponentDependencies []ComponentDependency `json:"componentDependencies"`
	Snapshot              SnapshotReport        `json:"snapshot"`
	Nodes                 []shared.Node         `json:"nodes"`
	Relations             []shared.Relation     `json:"relations"`
	Diagnostics           []shared.Diagnostic   `json:"diagnostics"`
	Documents             int                   `json:"documents"`
	Sources               map[string][]byte     `json:"-"`
}

func CaptureGraph(ctx context.Context, req InputRequest, maxDocuments int, explicit *tsgo.Environment, cache *tsenv.Cache) (*GraphSnapshot, error) {
	if maxDocuments <= 0 {
		return nil, fmt.Errorf("document limit must be positive")
	}
	captured, err := Capture(ctx, req)
	if err != nil {
		return nil, err
	}
	// Full repository graphs include source-use nodes and relations; the
	// general-purpose CodeGraph defaults can exhaust these before binding ends.
	return captured.graph(ctx, maxDocuments, shared.Options{
		// Each full projection scans the published graph within the capture deadline.
		QueryTimeout: 30 * time.Second,
		MaxNodes:     250000, MaxRelations: 1000000, ResourceReferences: nodejs.ResourceReferences(),
	}, explicit, cache)
}

// Graph builds from this retained capture without selecting or rereading repository contents.
// +spec=Shared tooling and dependency tags exclude graph material before document budgets while the captured snapshot remains intact.
// +spec=Only source material is parsed for symbols; other documents remain context and recognized manifests supply metadata.
// +link=repo://docs/view.md
func (captured *CapturedSnapshot) Graph(ctx context.Context, maxDocuments int, opts shared.Options) (*GraphSnapshot, error) {
	return captured.graph(ctx, maxDocuments, opts, nil, nil)
}

func (captured *CapturedSnapshot) graph(ctx context.Context, maxDocuments int, opts shared.Options, explicit *tsgo.Environment, cache *tsenv.Cache) (*GraphSnapshot, error) {
	report, contents := captured.Report, captured.Contents
	repo := &git.Repository{Root: report.Checkout}
	origin, err := repo.Origin(ctx)
	if err != nil {
		return nil, err
	}
	layout, err := project.Load(contents.Files, origin)
	if err != nil {
		return nil, err
	}
	if opts.Components == nil {
		opts.Components = layout.GraphComponents()
	}
	var declarations []tsenv.Report
	if explicit != nil {
		opts.Components = withTypeScript(opts.Components, ".", &explicit.Declarations, &explicit.Project)
	} else if _, ok := contents.Files[project.TypeScriptDeclarationsPath]; !ok && cache != nil && report.Input == "working_tree" {
		var libraries map[string]*shared.TypeScriptLibrary
		libraries, declarations, err = cache.Load(ctx, report.Checkout, layout, contents.Files)
		if err != nil {
			return nil, err
		}
		for i, c := range opts.Components {
			opts.Components[i].TypeScriptLibrary = libraries[c.Root]
		}
	}
	// The viewer requests all direct edges at each level, bounded by the
	// publication budget. Keep explicit lower query limits from callers.
	if opts.MaxResultRows == 0 {
		opts.MaxResultRows = max(opts.MaxRelations, 100000)
	}
	if opts.MaxResultBytes == 0 {
		opts.MaxResultBytes = 64 << 20
	}
	result, err := captured.BuildGraph(ctx, maxDocuments, opts)
	if err != nil {
		return nil, err
	}
	diagnostics := append(result.InputDiagnostics, result.Report.Diagnostics...)
	if diagnostics == nil {
		diagnostics = []shared.Diagnostic{}
	}
	s := &GraphSnapshot{Repository: layout, TypeScript: declarations, Snapshot: report, Nodes: result.Graph.Nodes(), Relations: result.Graph.Relations(), Diagnostics: diagnostics, Documents: result.Documents, Sources: result.Sources}
	rows, err := result.Graph.Query(ctx, "MATCH (s) WHERE s.level = 'symbol' RETURN s.id AS id ORDER BY s.id", nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(err, shared.ErrQueryBudget) && !errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("query symbol nodes: %w", err)
		}
		s.Diagnostics = append(s.Diagnostics, shared.Diagnostic{Code: "dependency_query_budget", Message: "symbol nodes: " + err.Error(), Subject: shared.DeclarationsSubject})
	} else {
		s.SymbolIDs = make([]string, 0, len(rows))
		for _, row := range rows {
			s.SymbolIDs = append(s.SymbolIDs, row["id"].(string))
		}
	}
	for _, q := range []struct {
		level  string
		target *[]shared.Relation
	}{{"document", &s.DocumentDependencies}, {"directory", &s.DirectoryDependencies}} {
		edges, err := codegraph.Dependencies(ctx, result.Graph, q.level)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !errors.Is(err, shared.ErrQueryBudget) && !errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			s.Diagnostics = append(s.Diagnostics, shared.Diagnostic{Code: "dependency_query_budget", Message: err.Error(), Subject: shared.RelationsSubject})
			continue
		}
		*q.target = edges
	}
	if err := s.componentDependencies(ctx, result.Graph); err != nil {
		return nil, err
	}
	return s, nil
}

// BuildGraph exposes CodeGraph queries over the exact captured bytes.
// +spec=Binary and archive materials stay in snapshot identity but are excluded before viewer document limits.
// +link=repo://docs/view.md
func (captured *CapturedSnapshot) BuildGraph(ctx context.Context, maxDocuments int, opts shared.Options) (*GraphResult, error) {
	if opts.Admission == nil {
		opts.Admission = &shared.AdmissionPolicy{
			ParseTags:    []shared.Tag{shared.SourceTag},
			ExcludedTags: []shared.Tag{shared.ToolingTag, shared.DependencyTag, shared.BinaryTag, shared.ArchiveTag},
		}
	}
	opts.MaxDocuments = maxDocuments
	if opts.MaxDocumentBytes == 0 {
		opts.MaxDocumentBytes = 2 << 20
	}
	opts.MaxSourceBytes = 128 << 20
	source, err := newRetainedGraphSource(captured.Report.Snapshot, captured.Contents)
	if err != nil {
		return nil, err
	}
	return GraphFromSource(ctx, source, GraphOptions{CodeGraph: opts})
}
