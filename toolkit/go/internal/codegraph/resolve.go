package codegraph

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	shared "github.com/compforge/codegraph"
)

type manifest struct {
	Name                 string                     `json:"-"`
	Exports              json.RawMessage            `json:"exports"`
	Main                 string                     `json:"main"`
	Module               string                     `json:"module"`
	Dependencies         map[string]json.RawMessage `json:"dependencies"`
	DevDependencies      map[string]json.RawMessage `json:"devDependencies"`
	PeerDependencies     map[string]json.RawMessage `json:"peerDependencies"`
	OptionalDependencies map[string]json.RawMessage `json:"optionalDependencies"`
}

type resolver struct {
	gitlinks           map[string]bool
	resources          map[string][]byte
	files              map[string][]byte
	goFiles            map[string][]string
	modules            map[string]string
	packages           map[string]manifest
	python             map[string][]string
	configIssues       []Diagnostic
	configDependencies map[string][]string
}

func newResolver(files map[string][]byte, goFiles map[string][]string, modules map[string]string, resources map[string][]byte, gitlinks map[string]bool, manifests *shared.Graph) *resolver {
	r := &resolver{files: files, resources: resources, gitlinks: gitlinks, goFiles: goFiles, modules: modules, packages: map[string]manifest{}, python: map[string][]string{}, configDependencies: map[string][]string{}}
	for name, data := range files {
		if path.Base(name) == "package.json" {
			document, _ := manifests.Document(name)
			r.addPackage(name, data, document.Manifest)
		}
		if strings.HasSuffix(name, ".py") {
			parts := strings.Split(strings.TrimSuffix(name, ".py"), "/")
			if parts[len(parts)-1] == "__init__" {
				parts = parts[:len(parts)-1]
			}
			// Index possible source roots without importing project code. Multiple
			// matches are all retained, rather than guessing a PYTHONPATH order.
			for i := range parts {
				key := strings.Join(parts[i:], ".")
				r.python[key] = append(r.python[key], name)
			}
		}
	}
	r.checkTSConfigs()
	return r
}

func (r *resolver) addPackage(name string, data []byte, metadata *shared.ManifestMetadata) {
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		r.configIssues = append(r.configIssues, Diagnostic{Path: name, Kind: Imports, Code: "invalid_config", Message: "invalid package manifest"})
		return
	}
	if metadata != nil {
		m.Name = metadata.Name
	}
	r.packages[path.Dir(name)] = m
}

func (r *resolver) resolve(name, language string, imp shared.FactImport) ([]string, *importGuess) {
	switch language {
	case "go":
		return r.goImport(imp.Path)
	default:
		return r.jsImport(name, imp.Path)
	}
}

func (r *resolver) goImport(spec string) ([]string, *importGuess) {
	root, best := "", ""
	for candidate, module := range r.modules {
		if spec == module || strings.HasPrefix(spec, module+"/") {
			if len(module) > len(best) || module == best && candidate < root {
				root, best = candidate, module
			}
		}
	}
	if best == "" {
		return nil, nil
	}
	suffix := strings.TrimPrefix(strings.TrimPrefix(spec, best), "/")
	if suffix != "" && !fs.ValidPath(suffix) {
		return nil, nil
	}
	dir := path.Join(root, suffix)
	// Follow the target's module declaration, including repositories whose
	// nested module uses a different import path from its enclosing module.
	for owner := dir; owner != root && owner != "."; owner = path.Dir(owner) {
		if _, nested := r.modules[owner]; nested {
			return nil, nil
		}
	}
	for _, name := range r.goFiles[dir] {
		if !strings.HasSuffix(name, "_test.go") {
			return []string{"package:" + dir}, nil
		}
	}
	return nil, nil
}

func (r *resolver) jsImport(name, spec string) ([]string, *importGuess) {
	if strings.HasPrefix(spec, ".") {
		base := path.Join(path.Dir(name), spec)
		// A gitlink stores a revision, not a source module. Imports below it are
		// external; mapping them to the pointer would invent parent impact edges.
		for root := range r.gitlinks {
			if base == root || strings.HasPrefix(base, root+"/") {
				return nil, nil
			}
		}
		var candidates []string
		if strings.HasSuffix(base, ".js") || strings.HasSuffix(base, ".jsx") || strings.HasSuffix(base, ".mjs") || strings.HasSuffix(base, ".cjs") {
			baseWithoutExt := strings.TrimSuffix(base, path.Ext(base))
			candidates = append(candidates, baseWithoutExt+".ts", baseWithoutExt+".tsx", baseWithoutExt+".mts", baseWithoutExt+".cts")
		}
		candidates = append(candidates, base)
		for _, ext := range []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".json"} {
			candidates = append(candidates, base+ext, path.Join(base, "index"+ext))
		}
		var found []string
		for _, candidate := range candidates {
			if _, ok := r.files[candidate]; ok {
				found = append(found, candidate)
			}
		}
		found = unique(found)
		if len(found) > 1 {
			return nil, importCandidates("ambiguous_import", found)
		}
		if len(found) > 0 {
			return found, nil
		}
		return nil, nil
	}
	pkg := strings.Split(spec, "/")[0]
	if strings.HasPrefix(spec, "@") {
		parts := strings.Split(spec, "/")
		if len(parts) > 1 {
			pkg = strings.Join(parts[:2], "/")
		}
	}
	var localRoots []string
	for root, m := range r.packages {
		if m.Name != "" && pkg == m.Name {
			localRoots = append(localRoots, root)
		}
	}
	if len(localRoots) == 1 {
		return r.workspaceImport(localRoots[0], spec, pkg)
	}
	if len(localRoots) > 1 {
		var targets []string
		for _, root := range unique(localRoots) {
			found, guess := r.workspaceImport(root, spec, pkg)
			targets = append(targets, found...)
			if guess != nil {
				targets = append(targets, guess.Targets...)
			}
		}
		if len(targets) > 0 {
			return nil, importCandidates("workspace_package_candidates", targets)
		}
		return nil, nil
	}
	return nil, nil // No captured target: omit the relation.
}

// importGuess is transient resolver output; candidates become inferred edges.
type importGuess struct {
	Targets []string
	Basis   string
}

func importCandidates(code string, targets []string) *importGuess {
	return &importGuess{Targets: unique(targets), Basis: code}
}

func (r *resolver) pythonTargets(keys []string) []string {
	var targets []string
	for _, key := range keys {
		targets = append(targets, r.python[key]...)
	}
	// Package initializers can themselves import changed sources.
	for _, name := range append([]string{}, targets...) {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			init := path.Join(dir, "__init__.py")
			if _, ok := r.files[init]; ok {
				targets = append(targets, init)
			}
		}
	}
	return unique(targets)
}
