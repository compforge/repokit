package codegraph

import (
	"cmp"
	"container/heap"
	"context"
	"fmt"
	"slices"
	"strings"

	shared "github.com/compforge/codegraph"
)

// Diagnostic preserves local extraction and repository-resolution gaps.
type Diagnostic struct {
	Path, Code, Message string
	Kind                Kind
	Line                int
	Subject             shared.DiagnosticSubject
	Location            shared.Location
	Outline             *shared.OutlineCoverage
}

type QueryResult struct{ Paths map[string]Path }

// EvidenceRank orders evidence for repokit's policy without rewriting native
// CodeGraph confidence. Scoped evidence uses the strong path tier; name-only
// and heuristic evidence use weak. This mapping is a repokit decision.
func EvidenceRank(c Confidence) int {
	switch c {
	case "", Exact:
		return 0
	case Strong, Scoped:
		return 1
	default:
		return 2
	}
}

func dependencyStep(kind Kind) int {
	switch kind {
	case Contains, PackageMember, Reexports:
		return 0
	default:
		return 1
	}
}

// ComparePaths prefers evidence strength, then dependency distance, then a
// stable shortest explanation. Distances are ranking signals, not probabilities.
func ComparePaths(a, b Path) int {
	if c := cmp.Compare(EvidenceRank(a.Confidence), EvidenceRank(b.Confidence)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Distance, b.Distance); c != 0 {
		return c
	}
	if c := cmp.Compare(len(a.Relations), len(b.Relations)); c != 0 {
		return c
	}
	return strings.Compare(strings.Join(a.Nodes, "\x00"), strings.Join(b.Nodes, "\x00"))
}

type routeStep struct {
	node            string
	distance, steps int
}
type routeQueue []routeStep

func (q routeQueue) Len() int { return len(q) }
func (q routeQueue) Less(i, j int) bool {
	if q[i].distance != q[j].distance {
		return q[i].distance < q[j].distance
	}
	if q[i].steps != q[j].steps {
		return q[i].steps < q[j].steps
	}
	return q[i].node < q[j].node
}
func (q routeQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *routeQueue) Push(x any)   { *q = append(*q, x.(routeStep)) }
func (q *routeQueue) Pop() any     { old := *q; x := old[len(old)-1]; *q = old[:len(old)-1]; return x }

// Query selects the strongest path to each candidate, then the shortest one
// within that tier. Three bounded searches avoid losing a short weaker prefix
// that becomes preferable after a later weak edge. Zero-cost ownership edges
// project callers to files without treating their siblings as called symbols.
// +spec=`Uncertain relations remain evidence; missing paths do not prove independence`
func (g *ImpactIndex) Query(ctx context.Context, seeds, candidates []string, kinds []Kind) (QueryResult, error) {
	return g.rank(ctx, seeds, candidates, kinds, nil)
}

func (g *ImpactIndex) rank(ctx context.Context, seeds, candidates []string, kinds []Kind, documents map[string][]Relation) (QueryResult, error) {
	allowed := map[Kind]bool{}
	for _, kind := range kinds {
		allowed[kind] = true
	}
	seedFiles := map[string]bool{}
	for _, id := range seeds {
		if n, ok := g.Nodes[id]; ok && (n.Kind == "symbol" || n.Kind == "binding") {
			seedFiles[n.File] = true
		}
	}
	result := QueryResult{Paths: map[string]Path{}}
	for rank := 0; rank <= 2; rank++ {
		if err := ctx.Err(); err != nil {
			return QueryResult{}, err
		}
		next := map[string]Relation{}
		distances := map[string]routeStep{}
		queue := &routeQueue{}
		for _, seed := range unique(seeds) {
			if _, ok := g.Nodes[seed]; !ok {
				continue
			}
			step := routeStep{node: seed}
			distances[seed], next[seed] = step, Relation{}
			heap.Push(queue, step)
		}
		for queue.Len() > 0 {
			if err := ctx.Err(); err != nil {
				return QueryResult{}, err
			}
			current := heap.Pop(queue).(routeStep)
			if distances[current.node] != current {
				continue
			}
			edges := append(slices.Clone(g.incoming[current.node]), documents[current.node]...)
			slices.SortFunc(edges, compareRelations)
			for _, edge := range edges {
				if err := ctx.Err(); err != nil {
					return QueryResult{}, err
				}
				if !allowed[edge.Kind] || EvidenceRank(edge.Confidence) > rank {
					continue
				}
				// A symbol seed must not immediately widen to its whole file.
				// Other reached declarations may project to their containing file.
				if edge.Kind == Contains && seedFiles[edge.From] {
					continue
				}
				step := routeStep{node: edge.From, distance: current.distance + dependencyStep(edge.Kind), steps: current.steps + 1}
				if old, ok := distances[edge.From]; ok && (old.distance < step.distance || old.distance == step.distance && old.steps <= step.steps) {
					continue
				}
				distances[edge.From], next[edge.From] = step, edge
				heap.Push(queue, step)
			}
		}
		targets := candidates
		if targets == nil {
			for node := range distances {
				targets = append(targets, node)
			}
			slices.Sort(targets)
		}
		for _, target := range targets {
			if _, exists := result.Paths[target]; exists {
				continue
			}
			step, reached := distances[target]
			if !reached {
				continue
			}
			route := Path{Confidence: Exact, Distance: step.distance}
			for node := target; ; {
				if err := ctx.Err(); err != nil {
					return QueryResult{}, err
				}
				route.Nodes = append(route.Nodes, node)
				edge := next[node]
				if edge.To == "" {
					break
				}
				if EvidenceRank(edge.Confidence) > EvidenceRank(route.Confidence) {
					route.Confidence = Strong
					if EvidenceRank(edge.Confidence) == 2 {
						route.Confidence = Weak
					}
				}
				route.Relations = append(route.Relations, cloneRelation(edge))
				node = edge.To
			}
			result.Paths[target] = route
		}
	}
	return result, nil
}

func compareRelations(a, b Relation) int {
	if c := cmp.Compare(a.From, b.From); c != 0 {
		return c
	}
	if c := cmp.Compare(EvidenceRank(a.Confidence), EvidenceRank(b.Confidence)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if c := cmp.Compare(a.File, b.File); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Line, b.Line); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Basis, b.Basis); c != 0 {
		return c
	}
	return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Confidence, b.Confidence),
		cmp.Compare(a.To, b.To), cmp.Compare(a.Location.Path, b.Location.Path),
		cmp.Compare(a.Location.StartByte, b.Location.StartByte), cmp.Compare(a.Location.EndByte, b.Location.EndByte),
		cmp.Compare(a.Location.Line, b.Location.Line), cmp.Compare(a.Location.Column, b.Location.Column),
		cmp.Compare(a.Location.EndLine, b.Location.EndLine), cmp.Compare(a.Location.EndColumn, b.Location.EndColumn))
}

// +spec=Document paths can widen file seeds only. A symbol seed must retain its declaration chain even in a mixed diff.
// +link=repo://docs/diff.md
// Query selects evidence at the granularity of the changed entity.
// It does not parse additional source or apply a test-selection policy.
func (r BuildResult) Query(ctx context.Context, entries, candidates []string, kinds []Kind) (QueryResult, error) {
	if r.Graph == nil || !slices.Contains(kinds, DependsOn) {
		return r.Index.Query(ctx, entries, candidates, kinds)
	}
	var files, symbols []string
	for _, id := range entries {
		if r.Index.Nodes[id].Kind == "file" {
			files = append(files, id)
		} else {
			symbols = append(symbols, id)
		}
	}
	if len(files) == 0 {
		return r.Index.Query(ctx, entries, candidates, kinds)
	}
	deps, err := Dependencies(ctx, r.Graph, "document")
	if err != nil {
		return QueryResult{}, err
	}
	// Rank by the original operation and confidence. A projected edge can
	// have several proofs with different kinds and evidence strengths.
	proofs := map[string]*Relation{}
	for _, edges := range r.Index.incoming {
		for i := range edges {
			if edges[i].ID != "" {
				proofs[edges[i].ID] = &edges[i]
			}
		}
	}
	incoming := map[string][]Relation{}
	for _, d := range deps {
		if err := ctx.Err(); err != nil {
			return QueryResult{}, err
		}
		a, _ := r.Graph.Node(d.Source)
		b, _ := r.Graph.Node(d.Target)
		for _, id := range d.SourceRelationIDs {
			proof, ok := proofs[id]
			if !ok {
				continue
			}
			edge := *proof
			edge.From, edge.To = a.Path, b.Path
			edge.SourceRelationIDs = d.SourceRelationIDs
			incoming[b.Path] = append(incoming[b.Path], edge)
		}
	}
	routes, err := r.Index.rank(ctx, files, candidates, kinds, incoming)
	if err != nil || len(symbols) == 0 {
		return routes, err
	}
	fine, err := r.Index.Query(ctx, symbols, candidates, kinds)
	if err != nil {
		return QueryResult{}, err
	}
	for id, path := range fine.Paths {
		if old, ok := routes.Paths[id]; !ok || ComparePaths(path, old) < 0 {
			routes.Paths[id] = path
		}
	}
	return routes, nil
}

// Dependencies reads a single level from the published snapshot. The original
// proof IDs distinguish a projected edge from a new language assertion.
func Dependencies(ctx context.Context, g *shared.Graph, level string) ([]shared.Relation, error) {
	rows, err := g.Query(ctx, `MATCH ()-[r:depends_on]->() WHERE r.level = $level RETURN r ORDER BY r.id`, map[string]any{"level": level})
	if err != nil {
		return nil, fmt.Errorf("query %s dependencies in %s: %w", level, g.Snapshot(), err)
	}
	edges := make([]shared.Relation, 0, len(rows))
	for _, row := range rows {
		edges = append(edges, row["r"].(shared.Relation))
	}
	return edges, nil
}
