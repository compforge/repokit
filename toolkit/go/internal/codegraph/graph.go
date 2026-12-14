// Package codegraph supplies repository context to CodeGraph and ranks impact evidence.
// It has no dependency on diff, test discovery, Git, or execution policy.
package codegraph

import (
	"context"
	"slices"
	"strings"

	shared "github.com/compforge/codegraph/pkg"
)

// Kind shares the CodeGraph vocabulary; repository-only relations extend its open enum.
type Kind = shared.RelationKind

const (
	DependsOn     Kind = shared.DependsOn
	Overrides     Kind = shared.Overrides
	Contains      Kind = shared.Contains
	Imports       Kind = shared.Imports
	Calls         Kind = shared.Calls
	Reads         Kind = shared.Reads
	Writes        Kind = shared.Writes
	UsesType      Kind = shared.UsesType
	Captures      Kind = shared.Captures
	UsesResource  Kind = shared.UsesResource
	Aliases       Kind = shared.Aliases
	Extends       Kind = shared.Extends
	Implements    Kind = shared.Implements
	Reexports     Kind = "reexports"
	PackageMember Kind = "package_member"
	ConfigExtends Kind = "config_extends"
	ConfigScope   Kind = "config_scope" // Directory applicability, not a proven dependency.
)

type Node struct {
	ID                 string
	Kind               string // file, declared symbol, referenced binding, or module
	File               string
	Name               string
	StartLine, EndLine int // Declaration range; zero for unresolved bindings and aggregate nodes.
}

// Confidence retains source evidence tiers and repository inference levels.
// Empty means evidenced; strong/weak are consumer policy, not probabilities.
type Confidence string

const (
	Exact     Confidence = "exact"
	Scoped    Confidence = Confidence(shared.Scoped)
	NameOnly  Confidence = Confidence(shared.NameOnly)
	Heuristic Confidence = Confidence(shared.Heuristic)
	Strong    Confidence = "strong"
	Weak      Confidence = "weak"
)

type Relation struct {
	ID                string            `json:"id,omitempty"`
	Location          shared.Location   `json:"location,omitzero"`
	Basis             string            `json:"basis,omitempty"` // Repository-owned inference rule.
	SourceRelationIDs []string          `json:"sourceRelationIds,omitempty"`
	Evidence          []shared.Evidence `json:"evidence,omitempty"` // Native source proofs, without flattening.
	Confidence        Confidence        `json:"confidence,omitempty"`
	From              string            `json:"from"`
	To                string            `json:"to"`
	Kind              Kind              `json:"kind"`
	File              string            `json:"file,omitempty"`
	Line              int               `json:"line,omitempty"`
}

type Path struct {
	Nodes      []string
	Relations  []Relation
	Confidence Confidence
	Distance   int
}

// ImpactIndex is a reverse index for ranked impact routes over one snapshot.
// Only repository rules and selected proofs enter this index. Query relation kinds explicitly:
// ownership and configuration applicability are not dependency assertions.
// +spec=`Traversal never infers a relation from node names or file ownership`
type ImpactIndex struct {
	Nodes    map[string]Node
	incoming map[string][]Relation
	seen     map[relationKey]bool
}

func NewImpactIndex() *ImpactIndex {
	return &ImpactIndex{Nodes: map[string]Node{}, incoming: map[string][]Relation{}, seen: map[relationKey]bool{}}
}

func SymbolID(file, name string) string { return "symbol:" + file + "#" + name }
func ModuleID(file string) string       { return "any-symbol:" + file }

func (g *ImpactIndex) AddNode(n Node) { g.Nodes[n.ID] = n }
func (g *ImpactIndex) AddRelation(r Relation) {
	key := relationKey{r.ID, r.From, r.To, r.Kind, r.File, r.Line, r.Location, r.Basis, r.Confidence}
	if _, exists := g.seen[key]; r.From == r.To || exists {
		return
	}
	g.ensureEndpoint(r.From)
	g.ensureEndpoint(r.To)
	r = cloneRelation(r)
	g.seen[key] = true
	g.incoming[r.To] = append(g.incoming[r.To], r)
}

func (g *ImpactIndex) Incoming(id string) []Relation { return cloneRelations(g.incoming[id]) }

// Reverse returns stable confidence-ranked paths, retaining native edge evidence.
func (g *ImpactIndex) Reverse(seeds []string, kinds []Kind) map[string]Path {
	result, _ := g.Query(context.Background(), seeds, nil, kinds)
	return result.Paths
}

func unique(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

func ignoredDependency(name string) bool {
	for _, part := range strings.Split(name, "/") {
		switch part {
		case "node_modules", "vendor", ".venv", "venv", ".git":
			return true
		}
	}
	return false
}

// An explicit import names a binding even if its declaration is outside the
// expansion boundary. Preserve that reference without claiming a definition.
func (g *ImpactIndex) ensureEndpoint(id string) {
	if _, ok := g.Nodes[id]; ok {
		return
	}
	n := Node{ID: id, Kind: "file", File: id}
	if rest, ok := strings.CutPrefix(id, "symbol:"); ok {
		n.File, n.Name, _ = strings.Cut(rest, "#")
		n.Kind = "binding"
	} else {
		for _, prefix := range []string{"any-symbol:", "package:", "tests:"} {
			if rest, ok := strings.CutPrefix(id, prefix); ok {
				n.Kind = "module"
				n.File = rest
				break
			}
		}
	}
	g.AddNode(n)
}

// Proof arrays are payload, not a second occurrence identity. Shared relations
// arrive already aggregated by CodeGraph; repository edges retain their rule key.
type relationKey struct {
	ID, From, To string
	Kind         Kind
	File         string
	Line         int
	Location     shared.Location
	Basis        string
	Confidence   Confidence
}

func cloneRelation(r Relation) Relation {
	r.SourceRelationIDs = slices.Clone(r.SourceRelationIDs)
	r.Evidence = slices.Clone(r.Evidence)
	for i := range r.Evidence {
		if r.Evidence[i].Location != nil {
			loc := *r.Evidence[i].Location
			r.Evidence[i].Location = &loc
		}
	}
	return r
}
func cloneRelations(relations []Relation) []Relation {
	out := slices.Clone(relations)
	for i := range out {
		out[i] = cloneRelation(out[i])
	}
	return out
}
