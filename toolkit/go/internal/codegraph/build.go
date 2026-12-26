package codegraph

import (
	"context"
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/alitto/pond/v2"
	shared "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/semantics/nodejs"
	"golang.org/x/mod/modfile"
)

// DefaultFlowSteps bounds control flow and type proofs for one repository graph.
// +why=A full repository can exhaust the library's flow budget before reaching the publication limits.
// +link=repo://docs/codegraph.md
const DefaultFlowSteps = 8_000_000

// BuildOptions supplies a single captured version and bounded extraction needs.
// Files is a read-only catalog, not an instruction to parse every source.
type BuildOptions struct {
	Components      []shared.Component
	Admission       *shared.AdmissionPolicy // Publication policy chosen by the consumer.
	TagRules        []shared.TagRule        // Optional path classification for the published source graph.
	Snapshot        string                  // Publication identity for consumers comparing source versions.
	Files           map[string][]byte
	SourceFiles     map[string]bool   // nil allows all catalog sources; otherwise only listed sources may be parsed.
	Resources       map[string][]byte // Captured configuration resources; never source/candidate catalog.
	Gitlinks        map[string]bool
	Kinds           []Kind
	MaxDepth        int
	MaxFiles        int
	MaxNodes        int
	MaxRelations    int
	Extractor       *shared.Extractor       // Optional extractor shared across version-specific builders.
	ExtractionCache *shared.ExtractionCache // Optional raw facts shared across version-specific builders.
}

type BuildRequest struct {
	BuildOptions
	FilesToExpand []string
}

type BuildResult struct {
	Graph       *shared.Graph
	Index       *ImpactIndex
	ParsedFiles []string
	Diagnostics []Diagnostic
	Sources     map[string]Source
}

type frontier struct {
	file  string
	depth int
}

// Builder starts with an empty graph. Add explores only the supplied file and
// its bounded dependency workset within one captured version.
type Builder struct {
	req           BuildOptions
	result        BuildResult
	enabled       map[Kind]bool
	resolver      *resolver
	configIssues  []Diagnostic
	depths        map[string]int
	dependencies  map[string][]string
	visited       map[string]bool
	workset       map[string]shared.Document
	sourceGraph   *shared.Graph
	sourceBuilder *shared.Builder
	extractor     *shared.Extractor
	components    []shared.Component
	imports       []shared.ImportResolution
}

// +spec=Dependency material cannot supply source declarations or import candidates.
// +link=repo://docs/codegraph.md
func NewBuilder(ctx context.Context, req BuildOptions) (*Builder, error) {
	if req.MaxDepth < 0 || req.MaxFiles <= 0 {
		return nil, fmt.Errorf("codegraph requires a nonnegative depth and a positive file limit")
	}
	enabled := map[Kind]bool{}
	for _, kind := range req.Kinds {
		enabled[kind] = true
	}
	// Candidates must come from the repository before any manifest or import
	// lookup. Keep the original catalog for reporting explicit boundary roots.
	files := make(map[string][]byte, len(req.Files))
	for name, data := range req.Files {
		if IsDependencyMaterial(name) {
			continue
		}
		files[name] = data
	}
	// Catalog metadata supports resolution without parsing unrelated source.
	manifests, imports, err := buildManifests(ctx, files)
	if err != nil {
		return nil, err
	}
	modules := GoModules(manifests)
	var configIssues []Diagnostic
	for _, issue := range manifests.Report().Diagnostics {
		configIssues = append(configIssues, projectDiagnostic(issue))
	}
	goFiles := map[string][]string{}
	for name, data := range files {
		if Language(name) == "go" {
			goFiles[path.Dir(name)] = append(goFiles[path.Dir(name)], name)
		}
		if path.Base(name) != "go.mod" {
			continue
		}
		m, err := modfile.Parse(name, data, nil)
		if err != nil || m.Module == nil {
			delete(modules, path.Dir(name))
			configIssues = append(configIssues, Diagnostic{Path: name, Kind: Imports, Code: "invalid_config", Message: "cannot resolve Go module"})
			continue
		}
		// Go module identity comes from graph declarations; modfile validates
		// build configuration and exposes replace directives, which repokit owns.
		for _, replacement := range m.Replace {
			if replacement.New.Version == "" {
				configIssues = append(configIssues, Diagnostic{Path: name, Kind: Imports, Code: "unsupported_config", Message: "local replace directives are not resolved"})
			}
		}
	}
	resolver := newResolver(files, goFiles, modules, req.Resources, req.Gitlinks, manifests, imports)
	configIssues = append(configIssues, resolver.configIssues...)

	extractor := req.Extractor
	if extractor == nil {
		var err error
		extractor, err = shared.NewExtractor(shared.ExtractionOptions{Cache: req.ExtractionCache})
		if err != nil {
			return nil, err
		}
	}
	sourceBuilder, err := shared.NewBuilder(snapshotID(req), shared.Options{
		Admission: req.Admission, MaxDocuments: req.MaxFiles, MaxNodes: req.MaxNodes, MaxRelations: req.MaxRelations,
		Analysis:      shared.AnalysisLimits{FlowSteps: DefaultFlowSteps},
		MaxResultRows: req.MaxRelations, MaxResultBytes: 64 << 20, TagRules: req.TagRules, ResourceReferences: nodejs.ResourceReferences(),
	})
	if err != nil {
		return nil, err
	}
	return &Builder{req: req, result: BuildResult{Index: NewImpactIndex()}, enabled: enabled, resolver: resolver,
		configIssues: configIssues, depths: map[string]int{}, dependencies: map[string][]string{}, visited: map[string]bool{},
		workset: map[string]shared.Document{}, sourceGraph: sourceBuilder.Result(), sourceBuilder: sourceBuilder, extractor: extractor, components: moduleComponents(req.Components, modules)}, nil
}

func (b *Builder) link(from, to string, kind Kind, file string, line int) {
	if b.enabled[kind] {
		b.result.Index.AddRelation(Relation{From: from, To: to, Kind: kind, File: file, Line: line})
	}
}

// Add is idempotent for parsed files. Shallower additions can complete a previous
// depth-limited frontier without re-parsing already visited sources.
func (b *Builder) Add(ctx context.Context, files ...string) error {
	req, result, g := b.req, &b.result, b.result.Index
	resolver, enabled := b.resolver, b.enabled
	visited, link := b.visited, b.link
	var queue []frontier
	parent := ""
	// Keep submitted facts ahead of frontier traversal, but only within the
	// consumer's file budget. Add still publishes a complete graph before return.
	submitted := map[string]bool{}
	nextSubmission := 0
	pending := false
	tasks := map[string]pond.ResultTask[shared.Facts]{}
	// Always join admitted parser tasks, including on cancellation or a failed
	// exploration. Extraction never outlives this consumer operation.
	defer func() {
		for _, task := range tasks {
			<-task.Done()
		}
	}()
	enqueue := func(file string, depth int) {
		if parent != "" {
			b.dependencies[parent] = append(b.dependencies[parent], file)
		}
		if previous, ok := b.depths[file]; ok && previous <= depth {
			return
		}
		// Keep resolvable boundary references, but never submit their source facts.
		_, seen := b.depths[file]
		b.depths[file] = depth
		if _, exists := resolver.files[file]; exists && Language(file) != "" && req.SourceFiles != nil && !req.SourceFiles[file] {
			if !seen {
				result.Diagnostics = append(result.Diagnostics, Diagnostic{Path: file, Code: "source_scope", Message: "referenced source is outside the requested workset scope"})
			}
			return
		}
		queue = append(queue, frontier{file, depth})
	}
	// Submit newly discovered frontier files together. Parsing can run in
	// parallel while traversal consumes facts in queue order to retain root
	// priority, expansion limits and deterministic relation evidence.
	submitQueued := func() error {
		var batch []shared.Document
		batchNames := map[string]bool{}
		for _, item := range queue[nextSubmission:] {
			if len(b.workset)+len(submitted)+len(batch) >= req.MaxFiles {
				break
			}
			name := item.file
			if visited[name] || submitted[name] || batchNames[name] || req.Gitlinks[name] ||
				item.depth > req.MaxDepth {
				continue
			}
			data, exists := resolver.files[name]
			if !exists {
				continue
			}
			batch = append(batch, shared.Document{Path: name, Content: data})
			batchNames[name] = true
		}
		nextSubmission = len(queue)
		if len(batch) == 0 {
			return nil
		}
		pending = true
		for _, document := range batch {
			tasks[document.Path] = b.extractor.Submit(ctx, document)
			submitted[document.Path] = true
		}
		return nil
	}
	// Register every root before traversing dependencies, so root priority and
	// depth do not depend on which candidate happened to be added first.
	for _, file := range unique(files) {
		enqueue(file, 0)
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := submitQueued(); err != nil {
			return err
		}
		item := queue[i]
		name := item.file
		parent = ""
		if visited[name] {
			for _, dependency := range unique(b.dependencies[name]) {
				enqueue(dependency, item.depth+1)
			}
			continue
		}
		if req.Gitlinks[name] {
			g.AddNode(Node{ID: name, Kind: "file", File: name})
			continue
		}
		data, exists := resolver.files[name]
		if !exists {
			if _, captured := req.Files[name]; captured {
				result.Diagnostics = append(result.Diagnostics, Diagnostic{Path: name, Code: "boundary_unavailable", Message: "dependency is outside source boundary"})
			}
			continue
		}
		if item.depth > req.MaxDepth {
			result.Diagnostics = append(result.Diagnostics, Diagnostic{Path: name, Code: "expansion_limit", Message: fmt.Sprintf("dependency depth limit reached: depth=%d limit=%d", item.depth, req.MaxDepth)})
			continue
		}
		if len(b.workset) >= req.MaxFiles {
			result.Diagnostics = append(result.Diagnostics, Diagnostic{Path: name, Code: "file_limit"})
			continue
		}
		// A later Add may reach a previously depth-limited file directly.
		result.Diagnostics = slices.DeleteFunc(result.Diagnostics, func(issue Diagnostic) bool {
			return issue.Path == name && (issue.Code == "expansion_limit" || issue.Code == "file_limit")
		})
		visited[name] = true
		parent = name
		g.AddNode(Node{ID: name, Kind: "file", File: name})
		language := Language(name)
		document := shared.Document{Path: name, Content: data}
		b.workset[name] = document
		if language != "" {
			result.ParsedFiles = append(result.ParsedFiles, name)
			g.AddNode(Node{ID: ModuleID(name), Kind: "module", File: name})
		}
		// Source extraction starts when the frontier is submitted. Waiting here
		// keeps dependency discovery ordered while other documents keep parsing.
		task := tasks[name]
		if task == nil {
			return fmt.Errorf("source document %s was not submitted", name)
		}
		sfacts, err := task.Wait()
		delete(submitted, name)
		var imports []shared.FactImport
		var exports map[string]string
		var statements []shared.Statement
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if failure := b.sourceBuilder.AddFailure(document, err); failure != nil {
				return failure
			}
			result.Diagnostics = append(result.Diagnostics, Diagnostic{Path: name, Code: "parse_error", Subject: shared.DocumentSubject, Location: shared.Location{Path: name}, Message: err.Error()})
		} else {
			if err := b.sourceBuilder.Add(sfacts); err != nil {
				return fmt.Errorf("admit source facts: %w", err)
			}
			// Resource roots supply file endpoints, not source declarations. Both
			// source and resource documents consume the same admission budget.
			if language == "" {
				continue
			}
			for _, issue := range sfacts.Issues {
				if !keepBuildDiagnostic(issue.Code) {
					continue
				}
				result.Diagnostics = append(result.Diagnostics, projectDiagnostic(issue))
			}
			imports, exports, statements = sfacts.Imports, sfacts.Exports, sfacts.Statements
		}
		for public, local := range exports {
			link(SymbolID(name, public), SymbolID(name, local), Reexports, name, 0)
		}
		if language == "go" && enabled[PackageMember] {
			// Go's implicit package scope is a language rule. The _test suffix
			// separates test compilation units; it is not candidate selection.
			dir := path.Dir(name)
			pkg := "package:" + dir
			g.AddNode(Node{ID: pkg, Kind: "module", File: dir})
			link(name, pkg, PackageMember, name, 0)
			if strings.HasSuffix(name, "_test.go") {
				group := "tests:" + dir
				g.AddNode(Node{ID: group, Kind: "module", File: dir})
				link(group, name, PackageMember, name, 0)
				link(name, group, PackageMember, name, 0)
			} else {
				link(pkg, name, PackageMember, name, 0)
			}
			for _, member := range unique(resolver.goFiles[dir]) {
				if !strings.HasSuffix(member, "_test.go") {
					enqueue(member, item.depth)
				}
			}
		}
		if !enabled[Imports] {
			continue
		}
		var resolved []resolvedImport
		if language == "python" {
			var issues []Diagnostic
			resolved, issues = resolver.pythonImports(ctx, name, statements)
			result.Diagnostics = append(result.Diagnostics, issues...)
		} else {
			for _, imp := range imports {
				resolved = append(resolved, resolver.resolve(name, language, imp))
			}
		}
		b.addResolutions(name, language, resolved)
		for _, resolution := range resolved {
			imp, deps := resolution.reference, resolution.targets
			dependency := func(from, to string) {
				g.AddRelation(Relation{From: from, To: to, Kind: Imports, File: name, Line: imp.Location.Line, Confidence: resolution.confidence, Basis: resolution.basis})
			}

			for _, dep := range deps {
				// Record the known boundary edge even when expansion is limited.
				dependency(name, dep)
				if strings.HasPrefix(dep, "package:") {
					dir := strings.TrimPrefix(dep, "package:")
					for _, member := range unique(resolver.goFiles[dir]) {
						if !strings.HasSuffix(member, "_test.go") {
							enqueue(member, item.depth+1)
						}
					}
					continue
				}
				named := imp.Names
				if language == "python" && strings.TrimSuffix(path.Base(dep), ".py") == path.Base(strings.ReplaceAll(imp.Path, ".", "/")) {
					named = nil
				}
				if req.Gitlinks[dep] {
					enqueue(dep, item.depth+1)
					continue
				}
				if len(named) == 0 {
					dependency(name, ModuleID(dep))
				} else {
					for _, symbol := range named {
						dependency(name, SymbolID(dep, symbol))
					}
				}
				enqueue(dep, item.depth+1)
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	// Sample once after exploration, not once per omitted file. Heap allocation
	// includes the whole Go process and is neither retained live bytes nor peak RSS.
	var omitted []int
	for i, issue := range result.Diagnostics {
		if issue.Code == "file_limit" {
			omitted = append(omitted, i)
		}
	}
	if len(omitted) > 0 {
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		message := fmt.Sprintf("document budget exceeded: admitted=%d limit=%d omitted=%d; current process Go heap allocation=%.1f MiB (not RSS or peak); increase MaxFiles to expand the workset", len(b.workset), req.MaxFiles, len(omitted), float64(memory.HeapAlloc)/(1<<20))
		for _, i := range omitted {
			result.Diagnostics[i].Message = message
		}
	}
	if pending {
		// Exploration consumes Facts only. Bind once the admitted workset and
		// repository context are known, then project the immutable read model.
		if err := b.sourceBuilder.SetInputs(b.components, b.imports); err != nil {
			return err
		}
		graph, _, err := b.sourceBuilder.Build(ctx)
		if err != nil {
			return fmt.Errorf("build source workset: %w", err)
		}
		b.sourceGraph = graph
	}
	return nil
}

// Build is a batch convenience for callers that already have their explicit
// exploration files. It uses the same incremental builder as Add.
func Build(ctx context.Context, req BuildRequest) (BuildResult, error) {
	builder, err := NewBuilder(ctx, req.BuildOptions)
	if err != nil {
		return BuildResult{}, err
	}
	if err := builder.Add(ctx, req.FilesToExpand...); err != nil {
		return builder.Result(), err
	}
	return builder.Result(), ctx.Err()
}

// issueKind classifies shared extraction diagnostics into repokit's relation
// kinds; import-resolution gaps belong to the Imports relation evidence.
func issueKind(code string) Kind {
	switch code {
	case "dynamic_import", "context_limit", "unsupported_resource":
		return Imports
	default:
		return ""
	}
}

func snapshotID(req BuildOptions) string {
	if req.Snapshot != "" {
		return req.Snapshot
	}
	return "repokit"
}
