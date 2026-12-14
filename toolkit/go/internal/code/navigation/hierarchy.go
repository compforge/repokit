package navigation

import (
	"context"
	"fmt"

	cg "github.com/compforge/codegraph"
)

var typeKinds = []cg.NodeKind{cg.Class, cg.Interface, cg.Struct, cg.Type, cg.TypeAlias, cg.Trait, cg.Record, cg.Enum, cg.Union}

type Direction string

const (
	Parents  Direction = "parents"
	Children Direction = "children"
	Both     Direction = "both"
)

type HierarchyRequest struct {
	Position
	Direction Direction
}

// Entries are in depth-first order. Relation retains its original child-to-parent orientation.
type HierarchyEntry struct {
	Type         cg.Node     `json:"type"`
	Relation     cg.Relation `json:"relation"`
	Depth        int         `json:"depth"`
	AlreadyShown bool        `json:"alreadyShown,omitempty"`
}

type HierarchyReport struct {
	Declaration
	Direction Direction        `json:"direction"`
	Parents   []HierarchyEntry `json:"parents,omitempty"`
	Children  []HierarchyEntry `json:"children,omitempty"`
}

func (d Direction) Validate() error {
	switch d {
	case "", Both, Parents, Children:
		return nil
	default:
		return fmt.Errorf("direction must be parents, children, or both")
	}
}

// +spec=Traverse ancestors and descendants independently from the selected type. Preserve secondary and cyclic edges without expanding a type twice in one direction.
func Hierarchy(ctx context.Context, req HierarchyRequest) (HierarchyReport, error) {
	if err := req.Direction.Validate(); err != nil {
		return HierarchyReport{}, err
	}
	if req.Direction == "" {
		req.Direction = Both
	}
	decl, graph, err := resolve(ctx, req.Position, "type", typeKinds...)
	report := HierarchyReport{Declaration: decl, Direction: req.Direction}
	if err != nil {
		return report, err
	}
	if req.Direction != Children {
		report.Parents, err = walkTypes(ctx, graph, decl.Target.ID, Parents)
		if err != nil {
			return report, err
		}
	}
	if req.Direction != Parents {
		report.Children, err = walkTypes(ctx, graph, decl.Target.ID, Children)
	}
	return report, err
}

func walkTypes(ctx context.Context, graph *cg.Graph, root string, direction Direction) ([]HierarchyEntry, error) {
	seen := map[string]bool{root: true}
	// Each stack frame holds the remaining edges at that depth.
	edges, err := typeEdges(ctx, graph, root, direction)
	if err != nil {
		return nil, err
	}
	stack := [][]cg.Relation{edges}
	var entries []HierarchyEntry
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return entries, err
		}
		last := len(stack) - 1
		edges := stack[last]
		if len(edges) == 0 {
			stack = stack[:last]
			continue
		}
		edge := edges[0]
		stack[last] = edges[1:]
		id := edge.Target
		if direction == Children {
			id = edge.Source
		}
		node, ok := graph.Node(id)
		if !ok {
			return entries, fmt.Errorf("missing type node %s for relation %s", id, edge.ID)
		}
		entries = append(entries, HierarchyEntry{Type: node, Relation: edge, Depth: len(stack), AlreadyShown: seen[id]})
		if !seen[id] {
			seen[id] = true
			next, err := typeEdges(ctx, graph, id, direction)
			if err != nil {
				return nil, err
			}
			stack = append(stack, next)
		}
	}
	return entries, nil
}

// +spec=Query one hop per expanded type so secondary parents and cycles keep their original edges.
// +link=repo://docs/code.md
func typeEdges(ctx context.Context, graph *cg.Graph, id string, direction Direction) ([]cg.Relation, error) {
	query := `MATCH ({id: $id})-[r:extends|implements {level:'symbol'}]->() RETURN r ORDER BY r.id`
	if direction == Children {
		query = `MATCH ({id: $id})<-[r:extends|implements {level:'symbol'}]-() RETURN r ORDER BY r.id`
	}
	rows, err := graph.Query(ctx, query, map[string]any{"id": id})
	if err != nil {
		return nil, fmt.Errorf("type hierarchy %s of %s: %w", direction, id, err)
	}
	edges := make([]cg.Relation, 0, len(rows))
	for _, row := range rows {
		edges = append(edges, row["r"].(cg.Relation))
	}
	return edges, nil
}
