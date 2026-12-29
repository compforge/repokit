package navigation

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
)

// An absent line and column selects a file. Otherwise both address a type name.
type OutlineTarget struct {
	Path         string
	Line, Column int
}

func (t OutlineTarget) validate() error {
	if !fs.ValidPath(t.Path) || t.Path == "." {
		return fmt.Errorf("outline requires a repository-relative file")
	}
	if t.Line != 0 || t.Column != 0 {
		return (Position{Path: t.Path, Line: t.Line, Column: t.Column}).Validate()
	}
	return nil
}

type OutlineEntry struct {
	Kind         cg.NodeKind     `json:"kind"`
	Name         string          `json:"name"`
	Signature    string          `json:"signature,omitempty"`
	Location     cg.Location     `json:"location"`
	NameLocation *cg.Location    `json:"nameLocation,omitempty"`
	Children     []*OutlineEntry `json:"children,omitempty"`
}

type OutlineReport struct {
	Path        string          `json:"path"`
	Snapshot    string          `json:"snapshot"`
	Entries     []*OutlineEntry `json:"entries"`
	Diagnostics []cg.Diagnostic `json:"diagnostics,omitempty"`
}

// EntriesInRange selects declarations intersecting the inclusive, one-based line
// range in path, plus their ancestors. Invalid or unmatched ranges select nothing.
// +spec=Filtering a range preserves source order and owner context without modifying the original outline or including unrelated siblings.
func (r OutlineReport) EntriesInRange(path string, firstLine, lastLine int) []*OutlineEntry {
	if firstLine < 1 || lastLine < firstLine {
		return nil
	}
	var selectEntries func([]*OutlineEntry) []*OutlineEntry
	selectEntries = func(entries []*OutlineEntry) []*OutlineEntry {
		var selected []*OutlineEntry
		for _, entry := range entries {
			children := selectEntries(entry.Children)
			loc := entry.Location
			end := loc.EndLine
			if end > loc.Line && loc.EndColumn == 1 {
				end-- // The end of a CodeGraph location is exclusive.
			}
			intersects := loc.Path == path && loc.Line <= lastLine && end >= firstLine
			if intersects || len(children) > 0 {
				match := *entry
				match.Children = children
				selected = append(selected, &match)
			}
		}
		return selected
	}
	return selectEntries(r.Entries)
}

func Outline(ctx context.Context, req analysis.InputRequest, target OutlineTarget) (OutlineReport, error) {
	if err := target.validate(); err != nil {
		return OutlineReport{}, err
	}
	repo, err := git.Open(ctx, req.Repository)
	if err != nil {
		return OutlineReport{}, err
	}
	req.Repository = repo.Root
	source, err := analysis.OpenGraphSource(ctx, req)
	if err != nil {
		return OutlineReport{}, err
	}
	policy := cg.AnalysisAdmission()
	policy.NodeKinds = append(policy.NodeKinds, cg.Field, cg.Property, cg.Macro)
	policy.IncludeDependencyBridges = false
	opts := analysis.GraphOptions{CodeGraph: cg.Options{
		Admission: policy, MaxDocuments: 100000, Resources: cg.ResourcePolicy{MaxNodes: 250000, MaxRelations: 1000000},
		MaxDocumentBytes: 2 << 20, MaxSourceBytes: 128 << 20,
	}}
	if target.Line == 0 {
		opts.CodeGraph.Scope = []string{target.Path}
		opts.CodeGraph.MaxDocuments = 1
	} else if cg.Language(target.Path) == "go" {
		// Go receiver methods belong to the declaring package. Include its module
		// context without parsing unrelated packages to resolve a type's members.
		dir := path.Dir(target.Path)
		opts.CodeGraph.Scope = []string{dir}
		for ancestor := dir; ; ancestor = path.Dir(ancestor) {
			opts.CodeGraph.Scope = append(opts.CodeGraph.Scope, path.Join(ancestor, "go.mod"))
			if ancestor == "." {
				break
			}
		}
		opts.Select = func(name string, _ []cg.Tag) bool {
			return path.Base(name) == "go.mod" && slices.Contains(opts.CodeGraph.Scope, name) ||
				path.Dir(name) == dir && path.Ext(name) == ".go"
		}
	}
	result, err := analysis.GraphFromSource(ctx, source, opts)
	if err != nil {
		return OutlineReport{}, err
	}
	report, err := OutlineFromGraph(ctx, result.Graph, target)
	report.Diagnostics = append(report.Diagnostics, result.InputDiagnostics...)
	if err != nil {
		for _, d := range result.InputDiagnostics {
			if d.Location.Path == target.Path {
				return report, fmt.Errorf("%w: %s", err, d.Message)
			}
		}
	}
	return report, err
}

// +spec=File outlines retain same-file declarations. A type outline follows proven membership across files. A lexical declaration parent takes precedence over semantic grouping.
// +link=repo://docs/code.md
func OutlineFromGraph(ctx context.Context, graph *cg.Graph, target OutlineTarget) (OutlineReport, error) {
	report := OutlineReport{Path: target.Path, Entries: []*OutlineEntry{}}
	if err := target.validate(); err != nil {
		return report, err
	}
	if graph == nil {
		return report, fmt.Errorf("outline requires a code graph")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report.Snapshot = graph.Snapshot()
	for _, d := range graph.Report().Gaps() {
		if d.Subject == cg.ResourcesSubject || d.Subject == cg.RelationsSubject && d.Relation != "" && d.Relation != cg.Contains && d.Relation != cg.Encloses {
			continue
		}
		if target.Line != 0 || d.Location.Path == "" || d.Location.Path == target.Path {
			report.Diagnostics = append(report.Diagnostics, d)
		}
	}
	doc, ok := graph.Document(target.Path)
	if !ok || !slices.Contains(doc.Tags, cg.SourceTag) || doc.Language == "" {
		return report, fmt.Errorf("no indexed source document at %q", target.Path)
	}
	root := doc.Node
	if target.Line != 0 {
		node, err := declarationAt(graph, Position{Path: target.Path, Line: target.Line, Column: target.Column}, "type", typeKinds...)
		if err != nil {
			return report, err
		}
		root = node
	}
	children, err := outlineChildren(ctx, graph, target)
	if err != nil {
		return report, err
	}
	roots := children[root.ID]
	if target.Line != 0 {
		roots = []cg.Node{root}
	}
	report.Entries, err = outlineEntries(ctx, children, roots, target.Path, map[string]bool{})
	return report, err
}

func outlineChildren(ctx context.Context, graph *cg.Graph, target OutlineTarget) (map[string][]cg.Node, error) {
	lexical, member := map[string]string{}, map[string]string{}
	for _, edge := range graph.Relations() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch edge.Kind {
		case cg.Encloses:
			if target.Line != 0 || edge.Location.Path == target.Path {
				lexical[edge.Target] = edge.Source
			}
		case cg.Contains:
			if !edge.Confidence.AtLeast(cg.Constrained) {
				continue
			}
			owner, ok := graph.Node(edge.Source)
			if !ok || owner.Location == nil || !slices.Contains(typeKinds, owner.Kind) || target.Line == 0 && owner.Location.Path != target.Path {
				continue
			}
			if old, exists := member[edge.Target]; exists && old != edge.Source {
				member[edge.Target] = "" // Multiple semantic owners do not establish a unique parent.
			} else {
				member[edge.Target] = edge.Source
			}
		}
	}
	children := map[string][]cg.Node{}
	for id, parent := range lexical {
		n, ok := graph.Node(id)
		if !ok || n.Location == nil {
			continue
		}
		if parent == cg.DocumentID(n.Location.Path) && member[id] != "" {
			parent = member[id]
		}
		children[parent] = append(children[parent], n)
	}
	return children, nil
}

func outlineEntries(ctx context.Context, children map[string][]cg.Node, nodes []cg.Node, path string, seen map[string]bool) ([]*OutlineEntry, error) {
	// Members in the selected file come first; other files are ordered by path.
	sort.Slice(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if a.Location.Path != b.Location.Path {
			if a.Location.Path == path {
				return true
			}
			if b.Location.Path == path {
				return false
			}
			return a.Location.Path < b.Location.Path
		}
		if a.Location.StartByte != b.Location.StartByte {
			return a.Location.StartByte < b.Location.StartByte
		}
		return a.ID < b.ID
	})
	entries := make([]*OutlineEntry, 0, len(nodes))
	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[n.ID] {
			return nil, fmt.Errorf("cyclic outline ownership at %s", n.ID)
		}
		seen[n.ID] = true
		signature := n.Signature
		if n.Language == "python" && (n.Kind == cg.Variable || n.Kind == cg.Constant || n.Kind == cg.Field || n.Kind == cg.Property) {
			// Python chained and unpacked assignments can share a header across distinct bindings.
			signature = ""
		}
		members := children[n.ID]
		switch n.Kind {
		case cg.Function, cg.Method, cg.Constructor:
			members = slices.DeleteFunc(members, func(child cg.Node) bool { return child.Kind == cg.Variable || child.Kind == cg.Constant })
		}
		nested, err := outlineEntries(ctx, children, members, path, seen)
		if err != nil {
			return nil, err
		}
		entries = append(entries, &OutlineEntry{
			Kind: n.Kind, Name: n.Name, Signature: signature,
			Location: *n.Location, NameLocation: n.NameLocation, Children: nested,
		})
	}
	return entries, nil
}
