package viewer

import (
	"encoding/json"
	"net/http"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go"
)

// Keep projected edges backed by their original evidence. Endpoints and proofs
// of an aggregate edge are requested separately when the reader opens it.
type projection struct {
	Nodes                 []*cg.Node                    `json:"nodes"`
	Relations             []*cg.Relation                `json:"relations"`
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
	switch level {
	case "All":
		writeJSON(w, struct {
			Nodes     []cg.Node     `json:"nodes"`
			Relations []cg.Relation `json:"relations"`
		}{g.Nodes, g.Relations})
		return
	case "Component", "Directory", "Document", "Symbol":
	default:
		http.Error(w, "invalid graph level", http.StatusBadRequest)
		return
	}
	view := projection{Nodes: []*cg.Node{}, Relations: []*cg.Relation{}}
	selected := map[string]bool{}
	if level == "Symbol" {
		view.Contributions = map[string][]string{}
	}
	roots := map[string]bool{}
	if level == "Component" {
		for _, c := range g.Components {
			roots[c.Root] = true
		}
		view.ComponentDependencies = g.ComponentDependencies
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		switch level {
		case "Component":
			if n.Kind != cg.DirectoryNodeKind || !roots[n.Path] {
				continue
			}
		case "Directory":
			if n.Kind != cg.DirectoryNodeKind {
				continue
			}
			if scope != "" {
				owner := g.Owner(n.Path)
				if owner == nil || owner.Root != path {
					continue
				}
			}
		case "Document":
			if n.Kind != cg.DocumentNodeKind || scope != "" && path != "." && n.Path != path && !strings.HasPrefix(n.Path, path+"/") {
				continue
			}
		case "Symbol":
			if !n.IsSymbol() || scope != "" && (n.Location == nil || n.Location.Path != path) {
				continue
			}
		}
		selected[n.ID] = true
		view.Nodes = append(view.Nodes, n)
	}
	if level == "Component" {
		writeJSON(w, view)
		return
	}
	include := func(edge *cg.Relation) {
		if selected[edge.Source] && selected[edge.Target] {
			view.Relations = append(view.Relations, edge)
		}
	}
	if level == "Document" {
		for i := range g.DocumentDependencies {
			include(&g.DocumentDependencies[i])
		}
	} else if level == "Directory" {
		for i := range g.DirectoryDependencies {
			include(&g.DirectoryDependencies[i])
		}
	}
	for i := range g.Relations {
		edge := &g.Relations[i]
		switch level {
		case "Directory":
			if edge.Kind == cg.LocatedIn {
				include(edge)
			}
		case "Document":
			if edge.Kind == cg.LinksTo {
				include(edge)
			}
		case "Symbol":
			switch edge.Kind {
			case cg.Uses, cg.Aliases, cg.Calls, cg.Reads, cg.Writes, cg.UsesType, cg.Captures, cg.Extends, cg.Implements, cg.Overrides, cg.Contains, cg.Encloses:
				include(edge)
			case cg.Declares:
				if selected[edge.Target] {
					view.Contributions[edge.Target] = append(view.Contributions[edge.Target], edge.Location.Path)
				}
			}
		}
	}
	writeJSON(w, view)
}

func evidence(w http.ResponseWriter, r *http.Request, g *repokit.GraphSnapshot) {
	var ids []string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&ids); err != nil || len(ids) == 0 {
		http.Error(w, "expected source relation IDs", http.StatusBadRequest)
		return
	}
	wanted := make(map[string]*cg.Relation, len(ids))
	for _, id := range ids {
		wanted[id] = nil
	}
	endpoints := map[string]bool{}
	for i := range g.Relations {
		edge := &g.Relations[i]
		if _, ok := wanted[edge.ID]; ok {
			wanted[edge.ID] = edge
			endpoints[edge.Source], endpoints[edge.Target] = true, true
		}
	}
	view := projection{Nodes: []*cg.Node{}, Relations: []*cg.Relation{}}
	for _, id := range ids {
		if edge := wanted[id]; edge != nil {
			view.Relations = append(view.Relations, edge)
		}
	}
	for i := range g.Nodes {
		if endpoints[g.Nodes[i].ID] {
			view.Nodes = append(view.Nodes, &g.Nodes[i])
		}
	}
	writeJSON(w, view)
}
