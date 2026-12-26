package codegraph

import (
	shared "github.com/compforge/codegraph"
	"maps"
	"slices"
)

// Catalog-only Go manifests still supply import roots for sparse worksets.
func moduleComponents(components []shared.Component, modules map[string]string) []shared.Component {
	out := slices.Clone(components)
	remaining := maps.Clone(modules)
	for i, c := range out {
		out[i].GoModule = modules[c.Root]
		delete(remaining, c.Root)
	}
	for _, root := range slices.Sorted(maps.Keys(remaining)) {
		out = append(out, shared.Component{Root: root, GoModule: remaining[root]})
	}
	return out
}

type importKey struct {
	start                         int
	document, path, from, binding string
}

func keyForImport(document string, imp shared.FactImport) importKey {
	return importKey{imp.Location.StartByte, document, imp.Path, imp.From, imp.Binding}
}

// Discovery owns repository configuration and module candidates; CodeGraph
// owns lexical binding and resolution against the final supplied workset.
func (b *Builder) addResolutions(name, language string, resolved []resolvedImport) {
	// Go uses the module-root map in every phase.
	if language == "go" {
		return
	}
	positions := map[importKey]int{}
	var inputs []shared.ImportResolution
	for _, resolution := range resolved {
		targets := resolution.targets
		if language == "python" {
			targets = resolution.modules
		}
		confidence := shared.Exact
		switch resolution.confidence {
		case Strong, Constrained:
			confidence = shared.Constrained
		case Weak, Speculative:
			confidence = shared.Speculative
		}
		imp := resolution.reference
		// Dynamic imports are consumer exploration evidence, not lexical imports.
		if imp.Location.Path == "" {
			continue
		}
		id := keyForImport(name, imp)
		if index, ok := positions[id]; ok {
			// Bounded Python interpretation may visit one lexical import in several
			// loop iterations. Preserve candidate union and the weakest context.
			input := &inputs[index]
			input.Targets = unique(append(input.Targets, targets...))
			input.Confidence = input.Confidence.Weaker(confidence)
			continue
		}
		positions[id] = len(inputs)
		inputs = append(inputs, shared.ImportResolution{Document: name, Import: imp, Targets: targets, Confidence: confidence, Basis: resolution.basis})
	}
	for _, input := range inputs {
		// Catalog-only name matches drive impact exploration, not lexical binding.
		// Forward only repository path/configuration evidence; otherwise CodeGraph
		// keeps its independent language rules and local unresolved diagnostics.
		if !input.Confidence.AtLeast(shared.Constrained) {
			continue
		}
		b.imports = append(b.imports, input)
	}
}
