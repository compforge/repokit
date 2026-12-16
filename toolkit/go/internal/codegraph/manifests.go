package codegraph

import (
	"context"
	"path"
	"slices"

	shared "github.com/compforge/codegraph"
)

// buildManifests prepares graph facts from captured configuration, without
// parsing source. Selection belongs to repokit; classification and declarations
// belong to codegraph. Fixture manifests remain facts, not implicit Components.
func buildManifests(ctx context.Context, files map[string][]byte) (*shared.Graph, *shared.ImportResolver, error) {
	var names, paths []string
	for name := range files {
		paths = append(paths, name)
		switch path.Base(name) {
		case "go.mod", "pyproject.toml", "package.json", "tsconfig.json":
			names = append(names, name)
		}
	}
	slices.Sort(names)
	docs := make([]shared.Document, 0, len(names))
	for _, name := range names {
		docs = append(docs, shared.Document{Path: name, Content: files[name]})
	}
	b, err := shared.NewBuilder("manifests", shared.Options{MaxDocuments: 4000, MaxSourceBytes: 64 << 20, TagLookup: shared.SnapshotTagLookup(docs)})
	if err != nil {
		return nil, nil, err
	}
	if err := b.AddDocuments(ctx, docs...); err != nil {
		return nil, nil, err
	}
	if _, err := b.Wait(ctx); err != nil {
		return nil, nil, err
	}

	// Reuse the admitted configuration facts. Parse failures already have a
	// diagnostic in the manifest graph and cannot supply resolution evidence.
	var configs []shared.Facts
	for _, doc := range docs {
		switch path.Base(doc.Path) {
		case "package.json", "tsconfig.json":
			task, err := b.GetDocument(doc.ID())
			if err != nil {
				return nil, nil, err
			}
			if facts, err := task.Wait(); err == nil {
				configs = append(configs, facts)
			}
		}
	}
	imports, err := shared.NewImportResolver(paths, configs...)
	if err != nil {
		return nil, nil, err
	}
	return b.Result(), imports, nil
}

// GoModules reads explicit graph declarations, never reconstructs a module name
// from paths. Manifest metadata, rather than optional classification tags,
// establishes format semantics. Repository resolution owns import traversal.
func GoModules(g *shared.Graph) map[string]string {
	modules := map[string]string{}
	for _, relation := range g.Relations() {
		if relation.Kind != shared.Declares {
			continue
		}
		from, ok := g.Node(relation.Source)
		if !ok || from.Kind != shared.DocumentNodeKind || from.Manifest == nil || from.Manifest.Format != "gomod" || from.Location == nil {
			continue
		}
		to, ok := g.Node(relation.Target)
		if ok && to.Kind == shared.Module {
			modules[path.Dir(from.Location.Path)] = to.Name
		}
	}
	return modules
}
