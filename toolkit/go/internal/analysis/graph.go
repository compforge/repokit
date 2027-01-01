package analysis

import (
	"context"
	"fmt"
	"slices"

	shared "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/semantics/nodejs"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
	"github.com/compforge/repokit/toolkit/go/internal/analysis/tsenv"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// ViewOptions applies to each capture and refresh. The zero value selects O1.
type ViewOptions struct {
	Components []string
	Level      cganalysis.Level
	Workers    int
}

// GraphAnalysis reports the selected plan, material coverage and document limit.
type GraphAnalysis struct {
	Components   []string         `json:"components,omitempty"`
	Level        cganalysis.Level `json:"level"`
	Candidates   int              `json:"candidates"`
	MaxDocuments int              `json:"maxDocuments"`
}

// GraphSnapshot retains the source bytes behind a published graph. The viewer
// consumes shared graph facts directly, without the impact-specific projection.
// +spec=`Graph nodes, relations and displayed source belong to one captured snapshot`
type GraphSnapshot struct {
	project.Repository
	Analysis              GraphAnalysis         `json:"analysis"`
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

// RepositoryResources bounds a whole-repository graph independently of
// analysis depth. Navigation must see the same potential callers as View.
// +link=repo://docs/codegraph.md
func RepositoryResources(workers int) shared.ResourcePolicy {
	return shared.ResourcePolicy{
		Concurrency: workers, MaxNodes: 2_000_000, MaxRelations: 4_000_000, MaxEvidence: 4_000_000,
		Analysis: shared.AnalysisLimits{
			Entities: 1_000_000, RawUses: 8_000_000, Uses: 4_000_000, Relations: 4_000_000, Evidence: 6_000_000,
			FlowSteps: 64_000_000, TypeSteps: 16_000_000, SelectionSteps: 20_000_000,
		},
	}
}

func CaptureGraph(ctx context.Context, req InputRequest, maxDocuments int, view ViewOptions, explicit *tsgo.Environment, cache *tsenv.Cache) (*GraphSnapshot, error) {
	if maxDocuments <= 0 {
		return nil, fmt.Errorf("document limit must be positive")
	}
	switch view.Level {
	case "":
		view.Level = cganalysis.O1
	case cganalysis.O0, cganalysis.O1, cganalysis.O2:
	default:
		return nil, fmt.Errorf("unknown analysis level %q (want O0, O1 or O2)", view.Level)
	}
	if view.Workers < 0 {
		return nil, fmt.Errorf("workers must be nonnegative")
	}
	captured, err := Capture(ctx, req)
	if err != nil {
		return nil, err
	}
	return captured.graph(ctx, maxDocuments, shared.Options{
		Level: view.Level, Resources: RepositoryResources(view.Workers), ResourceReferences: nodejs.ResourceReferences(),
	}, view.Components, explicit, cache)
}

// Graph builds from this retained capture without selecting or rereading repository contents.
// +spec=Shared tooling and dependency tags exclude graph material before document budgets while the captured snapshot remains intact.
// +spec=Only source material is parsed for symbols; other documents remain context and recognized manifests supply metadata.
// +link=repo://docs/view.md
func (captured *CapturedSnapshot) Graph(ctx context.Context, maxDocuments int, opts shared.Options) (*GraphSnapshot, error) {
	return captured.graph(ctx, maxDocuments, opts, nil, nil, nil)
}

func (captured *CapturedSnapshot) graph(ctx context.Context, maxDocuments int, opts shared.Options, roots []string, explicit *tsgo.Environment, cache *tsenv.Cache) (*GraphSnapshot, error) {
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
	// Resolve ownership against the entire layout before narrowing the visible catalog.
	full := layout
	roots = slices.Compact(slices.Sorted(slices.Values(roots)))
	var selectFile func(string, []shared.Tag) bool
	if len(roots) > 0 {
		selected := map[string]bool{}
		for _, root := range roots {
			if owner := full.Owner(root); owner == nil || owner.Root != root {
				return nil, fmt.Errorf("unknown Component %q", root)
			}
			selected[root] = true
		}
		layout.Components = nil
		for _, c := range full.Components {
			if selected[c.Root] {
				layout.Components = append(layout.Components, c)
			}
		}
		selectFile = func(name string, _ []shared.Tag) bool {
			if name == project.TypeScriptDeclarationsPath {
				return true
			}
			owner := full.Owner(name)
			return owner != nil && selected[owner.Root]
		}
	}
	if opts.Components == nil {
		opts.Components = layout.GraphComponents()
	}
	var declarations []tsenv.Report
	if explicit != nil {
		opts.Components = withTypeScript(opts.Components, ".", &explicit.Declarations, &explicit.Project)
	} else if _, ok := contents.Files[project.TypeScriptDeclarationsPath]; !ok && cache != nil && report.Input == "working_tree" {
		var libraries map[string]*shared.TypeScriptLibrary
		libraries, declarations, err = cache.Load(ctx, report.Checkout, full, contents.Files)
		if err != nil {
			return nil, err
		}
		for i, c := range opts.Components {
			opts.Components[i].TypeScriptLibrary = libraries[c.Root]
		}
	}
	result, err := captured.buildGraph(ctx, maxDocuments, opts, selectFile)
	if err != nil {
		return nil, err
	}
	diagnostics := append(result.InputDiagnostics, result.Report.Gaps()...)
	if diagnostics == nil {
		diagnostics = []shared.Diagnostic{}
	}
	s := &GraphSnapshot{Repository: layout, TypeScript: declarations, Snapshot: report, Nodes: result.Graph.Nodes(), Relations: result.Graph.Relations(), Diagnostics: diagnostics, Documents: result.Documents, Sources: result.Sources}
	level := opts.Level
	if level == "" {
		level = cganalysis.O2
	}
	s.Analysis = GraphAnalysis{Components: roots, Level: level, Candidates: result.Candidates, MaxDocuments: maxDocuments}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.SymbolIDs = result.Graph.SymbolIDs()
	s.DocumentDependencies = result.Graph.DocumentDependencies()
	s.DirectoryDependencies = result.Graph.DirectoryDependencies()
	if err := ctx.Err(); err != nil {
		return nil, err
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
	return captured.buildGraph(ctx, maxDocuments, opts, nil)
}

// +spec=Select by deepest ownership before charging the shared document and byte budgets.
// +link=repo://docs/view.md
func (captured *CapturedSnapshot) buildGraph(ctx context.Context, maxDocuments int, opts shared.Options, selectFile func(string, []shared.Tag) bool) (*GraphResult, error) {
	source, err := newRetainedGraphSource(captured.Report.Snapshot, captured.Contents)
	if err != nil {
		return nil, err
	}
	return GraphFromSource(ctx, source, GraphOptions{CodeGraph: snapshotOptions(maxDocuments, opts), Select: selectFile})
}

func snapshotOptions(maxDocuments int, opts shared.Options) shared.Options {
	if opts.Admission == nil {
		opts.Admission = viewerAdmission(opts.Level)
	}
	opts.MaxDocuments = maxDocuments
	if opts.MaxDocumentBytes == 0 {
		opts.MaxDocumentBytes = 2 << 20
	}
	opts.MaxSourceBytes = 128 << 20
	return opts
}

// CallSession retains the entire eligible catalog for reverse references.
// CodeGraph decides which documents need semantic analysis for each direction.
// +link=repo://docs/codegraph.md
func (captured *CapturedSnapshot) CallSession(ctx context.Context, path string) (*shared.Session, []shared.Diagnostic, error) {
	source, err := newRetainedGraphSource(captured.Report.Snapshot, captured.Contents)
	if err != nil {
		return nil, nil, err
	}
	opts := snapshotOptions(max(1, len(captured.Contents.Files)), shared.Options{Resources: RepositoryResources(0), Admission: shared.AnalysisAdmission()})
	materials, err := prepareGraphMaterials(ctx, source, GraphOptions{CodeGraph: opts, Prioritize: []string{path}})
	if err != nil {
		return nil, nil, err
	}
	paths := make([]string, len(materials.documents))
	for i, doc := range materials.documents {
		paths[i] = doc.Path
	}
	if !slices.Contains(paths, path) {
		return nil, materials.diagnostics, captured.OmittedDocumentError(path, materials.diagnostics)
	}
	session, err := shared.NewSession(cganalysis.Snapshot{ID: source.SnapshotID(), Documents: paths, Components: materials.components(len(paths))}, source, materials.options)
	return session, materials.diagnostics, err
}

// OmittedDocumentError explains why a required path is absent from the admitted catalog.
func (captured *CapturedSnapshot) OmittedDocumentError(path string, diagnostics []shared.Diagnostic) error {
	for _, d := range diagnostics {
		if d.Location.Path == path {
			return fmt.Errorf("file omitted from code graph: %s", d.Message)
		}
	}
	if _, opaque := captured.Contents.Opaque[path]; opaque {
		return fmt.Errorf("file %q exceeds the snapshot file byte limit", path)
	}
	return fmt.Errorf("file %q omitted from code graph", path)
}

// +spec=Keep material scope fixed. O1 attributes local initializers to their owner and retains dependency bridges.
// +link=repo://docs/view.md
func viewerAdmission(level cganalysis.Level) *shared.AdmissionPolicy {
	policy := &shared.AdmissionPolicy{ParseTags: []shared.Tag{shared.SourceTag}}
	if level == cganalysis.O1 {
		policy = shared.AnalysisAdmission()
	}
	policy.ExcludedTags = []shared.Tag{shared.ToolingTag, shared.DependencyTag, shared.BinaryTag, shared.ArchiveTag}
	return policy
}
