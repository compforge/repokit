package codegraph

import (
	"context"
	"path"
	"runtime"
	"slices"
	"strings"

	"github.com/alitto/pond/v2"
	shared "github.com/compforge/codegraph"
)

// BuildDocuments resolves repository package entries before CodeGraph binds
// symbols. Builder.Extract retains the same facts for AddDocuments.
// +spec=`Only unique package entries within the admitted snapshot supplement caller-provided resolutions`
// +link=repo://docs/codegraph.md
func BuildDocuments(ctx context.Context, snapshot string, docs []shared.Document, opts shared.Options) (*shared.Graph, shared.BuildReport, error) {
	if !slices.ContainsFunc(docs, func(doc shared.Document) bool { return path.Base(doc.Path) == "package.json" }) {
		return shared.Build(ctx, snapshot, docs, opts)
	}
	if opts.TagLookup == nil {
		opts.TagLookup = shared.SnapshotTagLookup(docs)
	}
	builder, err := shared.NewBuilder(snapshot, opts)
	if err != nil {
		return nil, shared.BuildReport{}, err
	}
	if err := resolvePackageEntries(ctx, builder, docs, opts); err != nil {
		return nil, builder.Report(), err
	}
	if err := builder.AddDocuments(ctx, docs...); err != nil {
		return nil, builder.Report(), err
	}
	report, err := builder.Wait(ctx)
	if err != nil {
		return nil, report, err
	}
	return builder.Result(), report, nil
}

// Collect only the facts needed to resolve package names. Keep results in
// document order so worker scheduling cannot affect the resolution context.
func resolvePackageEntries(ctx context.Context, b *shared.Builder, docs []shared.Document, opts shared.Options) error {
	workers := opts.BuildConcurrency
	if workers == 0 {
		workers = min(runtime.GOMAXPROCS(0), 4)
	}
	pool := pond.NewPool(workers)
	defer pool.StopAndWait()
	group := pool.NewGroupContext(ctx)
	imports := make([][]shared.FactImport, len(docs))
	r := resolver{files: make(map[string][]byte, len(docs)), packages: map[string]manifest{}}
	for i, doc := range docs {
		r.files[doc.Path] = doc.Content
		if path.Base(doc.Path) == "package.json" {
			facts, err := b.Extract(ctx, doc)
			if err == nil && facts.Manifest != nil && facts.Manifest.Name != "" {
				r.addPackage(doc.Path, doc.Content, facts.Manifest)
			}
			continue
		}
		switch shared.Language(doc.Path) {
		case "javascript", "typescript", "tsx":
			group.Submit(func() {
				// AddDocuments owns document-local parse diagnostics.
				if facts, err := b.Extract(ctx, doc); err == nil {
					imports[i] = facts.Imports
				}
			})
		}
	}
	if err := group.Wait(); err != nil {
		return err
	}
	if len(r.packages) == 0 {
		return nil
	}
	resolution := opts.ResolutionContext
	supplied := map[importKey]bool{}
	for _, entry := range resolution.Imports {
		supplied[keyForImport(entry.Document, entry.Import)] = true
	}
	resolution.Imports = slices.Clip(resolution.Imports)
	entries := map[string][]string{}
	for i, refs := range imports {
		name := docs[i].Path
		for _, imp := range refs {
			key := keyForImport(name, imp)
			if imp.Dynamic || imp.Path == "" || strings.HasPrefix(imp.Path, ".") || supplied[key] {
				continue
			}
			targets, ok := entries[imp.Path]
			if !ok {
				// Ambiguous package roots and conditional exports produce guesses
				// for impact exploration only.
				targets, _ = r.jsImport(name, imp.Path)
				entries[imp.Path] = targets
			}
			if len(targets) != 1 {
				continue
			}
			resolution.Imports = append(resolution.Imports, shared.ImportResolution{
				Document: name, Import: imp, Targets: targets, Confidence: shared.Constrained, Basis: "package_entry",
			})
			supplied[key] = true
		}
	}
	return b.SetResolutionContext(resolution)
}
