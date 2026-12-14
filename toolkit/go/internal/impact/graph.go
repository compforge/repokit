package impact

import (
	"slices"
	"strings"

	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
)

type impactPath struct {
	codegraph.Path
	Version string
	Seed    Seed
}

var impactKinds = []codegraph.Kind{codegraph.Imports, codegraph.Calls, codegraph.Reads, codegraph.Writes, codegraph.UsesType, codegraph.Captures, codegraph.UsesResource, codegraph.Aliases, codegraph.Extends, codegraph.Implements, codegraph.Overrides, codegraph.DependsOn, codegraph.Reexports, codegraph.PackageMember, codegraph.ConfigExtends, codegraph.Contains}

// Each version is traversed independently. Unioning edges first could invent a
// path whose first half existed only before and second half only after the diff.
func impactPaths(graphs []*codegraph.ImpactIndex, seeds []string, diagnostics bool) map[string]impactPath {
	kinds := slices.Clone(impactKinds)
	if diagnostics {
		kinds = append(kinds, codegraph.ConfigScope)
	}
	out := map[string]impactPath{}
	for index, g := range graphs {
		version := "before"
		if index == 1 {
			version = "after"
		}
		mergePaths(out, g.Reverse(seeds, kinds), version)
	}
	return out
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

func mergePaths(out map[string]impactPath, paths map[string]codegraph.Path, version string) {
	for id, route := range paths {
		old, ok := out[id]
		if !ok || codegraph.ComparePaths(route, old.Path) < 0 {
			out[id] = impactPath{Path: route, Version: version}
		}
	}
}
