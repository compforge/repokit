package viewer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

type projection struct {
	Nodes                 []cg.Node                     `json:"nodes"`
	Relations             []cg.Relation                 `json:"relations"`
	ComponentDependencies []repokit.ComponentDependency `json:"componentDependencies,omitempty"`
	Contributions         map[string][]string           `json:"contributions,omitempty"`
}

func graphView(w http.ResponseWriter, r *http.Request, g *repokit.GraphSnapshot) {
	q := r.URL.Query()
	level, scope, path := q.Get("level"), q.Get("scope"), q.Get("path")
	parent := map[string]string{"Directory": "Component", "Document": "Directory", "Symbol": "Document"}
	if (scope == "") != (path == "") || scope != "" && parent[level] != scope {
		http.Error(w, "invalid graph scope", http.StatusBadRequest)
		return
	}
	var view cg.GraphView
	switch level {
	case "All":
		view = g.Graph.View()
	case "Component":
		roots := map[string]bool{}
		for _, c := range g.Components {
			roots[c.Root] = true
		}
		view = g.Graph.Directories().Within(func(p string) bool { return roots[p] })
	case "Directory":
		view = g.Graph.Directories()
		if scope != "" {
			view = view.Within(func(p string) bool {
				owner := g.Owner(p)
				return owner != nil && owner.Root == path
			})
		}
	case "Document":
		view = g.Graph.Documents()
		if scope != "" && path != "." {
			view = view.Within(func(p string) bool { return p == path || strings.HasPrefix(p, path+"/") })
		}
	case "Symbol":
		view = g.Graph.Symbols()
		if scope != "" {
			view = view.Within(func(p string) bool { return p == path })
		}
	default:
		http.Error(w, "invalid graph level", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := streamGraph(r.Context(), bufio.NewWriterSize(w, 64<<10), g, view, level); err != nil && r.Context().Err() == nil {
		slog.Error("stream graph", "level", level, "error", err)
	}
}

// +spec=Read one publication throughout the response. Even All streams individual facts.
// +link=repo://docs/view.md
func streamGraph(ctx context.Context, w *bufio.Writer, g *repokit.GraphSnapshot, view cg.GraphView, level string) error {
	nodes := view.Nodes()
	var selected map[string]bool
	if level == "Symbol" {
		selected = map[string]bool{}
		nodes = func(yield func(cg.Node) bool) {
			for n := range view.Nodes() {
				selected[n.ID] = true
				if !yield(n) {
					return
				}
			}
		}
	}
	w.WriteString(`{"nodes":[`)
	if err := writeRows(ctx, w, nodes); err != nil {
		return err
	}
	w.WriteString(`],"relations":[`)
	if level != "Component" {
		if err := writeRows(ctx, w, view.Relations()); err != nil {
			return err
		}
	}
	w.WriteString("]")
	if level == "Component" && len(g.ComponentDependencies) > 0 {
		w.WriteString(`,"componentDependencies":[`)
		if err := writeRows(ctx, w, slices.Values(g.ComponentDependencies)); err != nil {
			return err
		}
		w.WriteString("]")
	}
	if len(selected) > 0 {
		// A declaration can contribute from outside the selected document.
		contributions := map[string][]string{}
		for e := range g.Graph.View().Relations(cg.Declares) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if selected[e.Target] {
				contributions[e.Target] = append(contributions[e.Target], e.Location.Path)
			}
		}
		if len(contributions) > 0 {
			w.WriteString(`,"contributions":`)
			data, err := json.Marshal(contributions)
			if err != nil {
				return err
			}
			w.Write(data)
		}
	}
	w.WriteString("}\n")
	return w.Flush()
}

func writeRows[T any](ctx context.Context, w *bufio.Writer, rows iter.Seq[T]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Reuse one encoding buffer. Encode appends a newline that belongs
	// only at the end of the response, not after every array element.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	first := true
	var row T
	for row = range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		buf.Reset()
		if err := enc.Encode(&row); err != nil {
			return err
		}
		if !first {
			w.WriteByte(',')
		}
		first = false
		if _, err := w.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))); err != nil {
			return err
		}
	}
	return nil
}

func evidence(w http.ResponseWriter, r *http.Request, g *repokit.GraphSnapshot) {
	var ids []string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&ids); err != nil || len(ids) == 0 {
		http.Error(w, "expected source relation IDs", http.StatusBadRequest)
		return
	}
	endpoints := map[string]bool{}
	result := projection{Nodes: []cg.Node{}, Relations: []cg.Relation{}}
	for _, id := range ids {
		if edge, ok := g.Graph.SourceRelation(id); ok {
			result.Relations = append(result.Relations, edge)
			endpoints[edge.Source], endpoints[edge.Target] = true, true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(endpoints)) {
		if node, ok := g.Graph.Node(id); ok {
			result.Nodes = append(result.Nodes, node)
		}
	}
	writeJSON(w, result)
}
