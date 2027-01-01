package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	shared "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// GraphResult retains the graph publication, admitted bytes and separate input
// coverage diagnostics. View identity is available from Graph.Snapshot(); this
// does not manufacture a content-capture report for a caller-owned view.
type GraphResult struct {
	Candidates       int
	Graph            *shared.Graph
	Report           cganalysis.GraphReport
	InputDiagnostics []shared.Diagnostic
	Documents        int
	Sources          map[string][]byte
}

// GraphOptions separates caller admission and priority from repository loading.
// CodeGraph's document, per-document byte and total byte limits must be positive.
// CodeGraph.Scope bounds directory entry; Select filters document formats.
// A nil CodeGraph.Admission excludes dependency materials.
// Callers should admit the manifests
// needed to establish identity for their selected source files.
type GraphOptions struct {
	// RetryOnBudget permits reduced coverage after a structured graph budget error.
	// Strict consumers leave this disabled.
	RetryOnBudget bool
	CodeGraph     shared.Options
	Prioritize    []string
	Select        func(path string, tags []shared.Tag) bool
}

// GraphFromSource prepares repository materials and publishes their shared graph.
// It never recaptures the source or guesses module names from path prefixes.
// +spec=`Graph, sources and diagnostics share the supplied view; metadata precedes prioritized sources and every omission is reported`
// +link=repo://docs/codegraph.md
func GraphFromSource(ctx context.Context, source GraphSource, opts GraphOptions) (*GraphResult, error) {
	materials, err := prepareGraphMaterials(ctx, source, opts)
	if err != nil {
		return nil, err
	}
	docs, diagnostics := materials.documents, materials.diagnostics
	cgOpts := materials.options
	var graph *shared.Graph
	var report cganalysis.GraphReport
	n := len(docs)
	for {
		cgOpts.Components = materials.components(n)
		graph, report, err = shared.Analyze(ctx, source.SnapshotID(), docs[:n], cgOpts)
		if err == nil || !opts.RetryOnBudget || !errors.Is(err, shared.ErrBuildBudget) || n <= 1 || ctx.Err() != nil {
			break
		}
		n /= 2
	}
	if err != nil {
		if materials.hasSummary(n) {
			return nil, fmt.Errorf("build code graph with %s: %w", project.TypeScriptDeclarationsPath, err)
		}
		return nil, fmt.Errorf("build code graph: %w", err)
	}
	if n < len(docs) {
		diagnostics = append(diagnostics, shared.Diagnostic{Code: "graph_budget", Subject: shared.DocumentSubject, Message: fmt.Sprintf("graph: omitted %d of %d documents; prioritized materials retained", len(docs)-n, len(docs))})
	}
	sources := map[string][]byte{}
	for _, doc := range docs[:n] {
		sources[doc.Path] = doc.Content
	}
	return &GraphResult{Candidates: materials.candidates, Graph: graph, Report: report, InputDiagnostics: diagnostics, Documents: n, Sources: sources}, nil
}

type declarationSummary struct {
	Root string `json:"root"`
	shared.TypeScriptDeclarations
}

type graphMaterials struct {
	documents    []shared.Document
	diagnostics  []shared.Diagnostic
	candidates   int
	options      shared.Options
	summary      int
	declarations *declarationSummary
}

func (m *graphMaterials) hasSummary(n int) bool { return m.summary >= 0 && m.summary < n }

// Budget retries derive ownership from the retained prefix only.
func (m *graphMaterials) components(n int) []shared.Component {
	components := m.options.Components
	if components == nil {
		components = project.SourceComponents(m.documents[:n])
	}
	if m.hasSummary(n) {
		components = withTypeScript(components, m.declarations.Root, &m.declarations.TypeScriptDeclarations, nil)
	}
	return components
}

func prepareGraphMaterials(ctx context.Context, source GraphSource, opts GraphOptions) (*graphMaterials, error) {
	if opts.CodeGraph.Admission == nil {
		opts.CodeGraph.Admission = &shared.AdmissionPolicy{ExcludedTags: []shared.Tag{shared.DependencyTag}}
	}
	cgOpts := opts.CodeGraph
	if cgOpts.Resources.Analysis.FlowSteps == 0 {
		cgOpts.Resources.Analysis.FlowSteps = codegraph.DefaultFlowSteps
	}
	if source == nil {
		return nil, fmt.Errorf("graph source is required")
	}
	if cgOpts.MaxDocuments <= 0 || cgOpts.MaxDocumentBytes <= 0 || cgOpts.MaxSourceBytes <= 0 {
		return nil, fmt.Errorf("graph source document and byte limits must be positive")
	}
	matcher, err := shared.NewTagMatcher(cgOpts.TagRules)
	if err != nil {
		return nil, err
	}
	files, rules, err := selectGraphMaterials(ctx, source, matcher, opts)
	if err != nil {
		return nil, err
	}
	priority := map[string]bool{}
	for _, name := range opts.Prioritize {
		priority[name] = true
	}
	metadata := func(name string) bool {
		return project.IsGraphConfig(name) || slices.Contains(matcher.Match(name), shared.ManifestTag)
	}
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i].Path, files[j].Path
		if metadata(a) != metadata(b) {
			return metadata(a)
		}
		if priority[a] != priority[b] {
			return priority[a]
		}
		return a < b
	})
	var docs []shared.Document
	diagnostics := []shared.Diagnostic{}
	issue := func(code, name, message string) {
		diagnostics = append(diagnostics, shared.Diagnostic{Code: code, Subject: shared.DocumentSubject, Location: shared.Location{Path: name}, Message: name + ": " + message})
	}
	var size int64
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		doc := shared.Document{Path: file.Path}
		if file.Size < 0 || file.Size > cgOpts.MaxDocumentBytes {
			issue("document_byte_limit", file.Path, "source unavailable or exceeds document byte limit")
			continue
		}
		if len(docs) >= cgOpts.MaxDocuments || size+file.Size > cgOpts.MaxSourceBytes {
			issue("document_limit", file.Path, "repository source budget reached")
			continue
		}
		data, loaded := rules[file.Path]
		var err error
		if !loaded {
			data, err = source.ReadSource(ctx, file.Path)
		}
		if err != nil {
			issue("source_unavailable", file.Path, err.Error())
			continue
		}
		if bytes.IndexByte([]byte(data), 0) >= 0 || !utf8.ValidString(data) {
			continue
		}
		if int64(len(data)) > cgOpts.MaxDocumentBytes || size+int64(len(data)) > cgOpts.MaxSourceBytes {
			issue("document_byte_limit", file.Path, "source exceeds byte limit")
			continue
		}
		doc.Content = []byte(data)
		docs = append(docs, doc)
		size += int64(len(data))
	}
	// +spec=Use only admitted snapshot bytes. An explicit environment takes precedence.
	// +link=repo://docs/codegraph.md#typescript-声明环境
	summary := -1
	var declarations *declarationSummary
	if !slices.ContainsFunc(cgOpts.Components, func(c shared.Component) bool {
		return c.TypeScriptDeclarations != nil || c.TypeScriptLibrary != nil || c.TypeScriptProvider != nil
	}) {
		summary = slices.IndexFunc(docs, func(d shared.Document) bool { return d.Path == project.TypeScriptDeclarationsPath })
		if summary >= 0 {
			declarations, err = decodeDeclarations(docs[summary].Content)
			if err != nil {
				return nil, err
			}
		}
	}

	return &graphMaterials{documents: docs, diagnostics: diagnostics, candidates: len(files), options: cgOpts, summary: summary, declarations: declarations}, nil
}

// A supplied summary can cover several components or a subtree of one.
// Preserve the discovered ownership facts and never mutate caller options.
func withTypeScript(components []shared.Component, root string, d *shared.TypeScriptDeclarations, library *shared.TypeScriptLibrary) []shared.Component {
	out := slices.Clone(components)
	found := false
	for i, c := range out {
		if c.Root == root {
			found = true
		}
		if root == "." || c.Root == root || strings.HasPrefix(c.Root, root+"/") {
			out[i].TypeScriptDeclarations = d
			out[i].TypeScriptLibrary = library
		}
	}
	if !found {
		out = append(out, shared.Component{Root: root, TypeScriptDeclarations: d, TypeScriptLibrary: library})
	}
	return out
}

func decodeDeclarations(data []byte) (*declarationSummary, error) {
	var declarations *declarationSummary
	if err := json.Unmarshal(data, &declarations); err != nil {
		return nil, fmt.Errorf("decode %s: %w", project.TypeScriptDeclarationsPath, err)
	}
	if declarations == nil {
		return nil, fmt.Errorf("decode %s: expected a declaration object", project.TypeScriptDeclarationsPath)
	}
	if declarations.Root == "" {
		declarations.Root = "."
	}
	return declarations, nil
}
