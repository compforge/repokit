package analysis

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/makefile"
	"golang.org/x/mod/modfile"
)

// ComponentDependency is directed from a consumer root to a provider root.
// Roots refer to existing layout bindings, including isolated components.
type ComponentDependency struct {
	Source   string              `json:"source"`
	Target   string              `json:"target"`
	Kind     string              `json:"kind"`
	Evidence []ComponentEvidence `json:"evidence"`
}

type ComponentEvidence struct {
	Confidence        cg.Confidence `json:"confidence,omitempty"`
	Path              string        `json:"path"`
	TargetPath        string        `json:"targetPath"`
	Declaration       string        `json:"declaration,omitempty"`
	SourceRelationIDs []string      `json:"sourceRelationIds,omitempty"`
}

// +spec=Resolve both endpoints independently against the deepest component in this snapshot. Nesting alone never creates a dependency.
// +link=repo://docs/repository.md
func (s *GraphSnapshot) componentDependencies(ctx context.Context, graph *cg.Graph) error {
	type key struct{ from, to, kind string }
	edges := make(map[key][]ComponentEvidence)
	add := func(kind string, proof ComponentEvidence) {
		from, to := s.Owner(proof.Path), s.Owner(proof.TargetPath)
		if from == nil || to == nil || from.Root == to.Root {
			return
		}
		k := key{from.Root, to.Root, kind}
		edges[k] = append(edges[k], proof)
	}
	for _, edge := range s.DocumentDependencies {
		if err := ctx.Err(); err != nil {
			return err
		}
		a, _ := graph.Node(edge.Source)
		b, _ := graph.Node(edge.Target)
		add("source", ComponentEvidence{Path: a.Path, TargetPath: b.Path, Confidence: edge.Confidence, SourceRelationIDs: edge.SourceRelationIDs})
	}
	// Match only explicit project names within one ecosystem. Multiple
	// providers of the same name are ambiguous even under different roots.
	type identity struct{ manifest, name string }
	providers := map[identity][]string{}
	for _, n := range s.Nodes {
		if n.Kind != cg.DocumentNodeKind || n.Manifest == nil || n.Manifest.Name == "" {
			continue
		}
		owner := s.Owner(n.Path)
		if owner == nil || path.Dir(n.Path) != owner.Root {
			continue
		}
		k := identity{path.Base(n.Path), n.Manifest.Name}
		providers[k] = append(providers[k], n.Path)
	}
	gap := func(file, reason string) {
		s.Diagnostics = append(s.Diagnostics, cg.Diagnostic{Code: "component_dependency", Subject: cg.DocumentSubject, Location: cg.Location{Path: file}, Message: reason})
	}
	for _, component := range s.Components {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, file := range component.Manifests {
			data, ok := s.Sources[file]
			if !ok {
				continue
			}
			refs, err := manifestReferences(file, data)
			if err != nil {
				gap(file, err.Error())
				continue
			}
			for _, name := range refs {
				matches := providers[identity{path.Base(file), name}]
				if len(matches) > 1 {
					gap(file, fmt.Sprintf("multiple components declare %q", name))
				}
				if len(matches) == 1 {
					add("manifest", ComponentEvidence{Path: file, TargetPath: matches[0], Declaration: name})
				}
			}
		}
		file := path.Join(component.Root, "Makefile")
		if data, ok := s.Sources[file]; ok {
			contract := makefile.Parse(ctx, data)
			if contract.Problem != "" {
				gap(file, contract.Problem)
				continue
			}
			for _, prereq := range contract.Prerequisites["build"] {
				if path.IsAbs(prereq) || contract.Targets[prereq] || strings.ContainsAny(prereq, "|;") {
					continue
				}
				target := path.Join(component.Root, prereq)
				if _, ok := s.Sources[target]; ok && fs.ValidPath(target) {
					add("build", ComponentEvidence{Path: file, TargetPath: target, Declaration: "build: " + prereq})
				}
			}
		}
	}
	s.ComponentDependencies = make([]ComponentDependency, 0, len(edges))
	for k, proofs := range edges {
		slices.SortFunc(proofs, func(a, b ComponentEvidence) int {
			return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.TargetPath, b.TargetPath), cmp.Compare(a.Declaration, b.Declaration))
		})
		s.ComponentDependencies = append(s.ComponentDependencies, ComponentDependency{Source: k.from, Target: k.to, Kind: k.kind, Evidence: proofs})
	}
	slices.SortFunc(s.ComponentDependencies, func(a, b ComponentDependency) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Target, b.Target), cmp.Compare(a.Kind, b.Kind))
	})
	return ctx.Err()
}

func manifestReferences(file string, data []byte) ([]string, error) {
	var refs []string
	switch path.Base(file) {
	case "go.mod":
		mod, err := modfile.ParseLax(file, data, nil)
		if err != nil {
			return nil, err
		}
		for _, r := range mod.Require {
			refs = append(refs, r.Mod.Path)
		}
	case "package.json":
		var pkg struct{ Dependencies, DevDependencies, OptionalDependencies, PeerDependencies map[string]string }
		if err := json.Unmarshal(data, &pkg); err != nil {
			return nil, err
		}
		for _, group := range []map[string]string{pkg.Dependencies, pkg.DevDependencies, pkg.OptionalDependencies, pkg.PeerDependencies} {
			for name, spec := range group {
				if strings.HasPrefix(spec, "workspace:") {
					refs = append(refs, name)
				}
			}
		}
	}
	slices.Sort(refs)
	return slices.Compact(refs), nil
}
