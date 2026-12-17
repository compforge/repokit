package codegraph

import (
	"context"
	"reflect"
	"slices"
	"testing"

	shared "github.com/compforge/codegraph"
)

func TestFactsContextConfigChangeRebindsWithSharedExtractor(t *testing.T) {
	cache, err := shared.NewExtractionCache(100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	extractor, err := shared.NewExtractor(shared.ExtractionOptions{Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"main.ts":    []byte("import {work} from '@lib/work'; export function caller(){work();}"),
		"v1/work.ts": []byte("export function work(){}"),
		"v2/work.ts": []byte("export function work(){}"),
	}
	build := func(root string, e *shared.Extractor) *Builder {
		t.Helper()
		files["package.json"] = []byte(`{"name":"@lib/work","exports":"./` + root + `/work.ts"}`)
		b, err := NewBuilder(context.Background(), BuildOptions{Files: files, Kinds: []Kind{Imports, Calls}, MaxDepth: 10, MaxFiles: 10, Extractor: e})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Add(context.Background(), "main.ts", "v1/work.ts", "v2/work.ts"); err != nil {
			t.Fatal(err)
		}
		calls := b.sourceGraph.RelationsFrom(b.sourceGraph.Find("main.ts", shared.Function, "caller")[0].ID, shared.Calls)
		if len(calls) != 1 {
			t.Fatalf("config target not bound: %+v", b.sourceGraph.Report())
		}
		target, _ := b.sourceGraph.Node(calls[0].Target)
		if target.Location.Path != root+"/work.ts" {
			t.Fatalf("stale config binding: %+v", target)
		}
		return b
	}
	before := build("v1", extractor)
	after := build("v2", extractor)
	fresh := build("v2", nil)
	afterResult, freshResult := after.Result(), fresh.Result()
	// Result projects a relation map into adjacency slices. Compare all content
	// in query order so map iteration cannot masquerade as a stale binding.
	for _, result := range []BuildResult{afterResult, freshResult} {
		for _, relations := range result.Index.incoming {
			slices.SortFunc(relations, compareRelations)
		}
	}
	// Compare the published facts below, excluding private query caches and locks.
	afterResult.Graph, freshResult.Graph = nil, nil
	if !reflect.DeepEqual(after.sourceGraph.Nodes(), fresh.sourceGraph.Nodes()) || !reflect.DeepEqual(after.sourceGraph.Relations(), fresh.sourceGraph.Relations()) || !reflect.DeepEqual(afterResult, freshResult) {
		t.Fatal("cached config change differs from fresh analysis")
	}
	original := before.sourceGraph.RelationsFrom(before.sourceGraph.Find("main.ts", shared.Function, "caller")[0].ID, shared.Calls)
	target, _ := before.sourceGraph.Node(original[0].Target)
	if target.Location.Path != "v1/work.ts" {
		t.Fatal("before graph changed after another build")
	}
}

func TestFactsPythonLoopContextAndInitializerSeparation(t *testing.T) {
	files := map[string][]byte{
		"main.py": []byte(`from pathlib import Path
import sys
ROOT = Path(__file__).parent
for root in [ROOT / 'a', ROOT / 'b']:
    sys.path.insert(0, str(root))
    from pkg.work import run
    run()
def caller():
    return run()
`),
		"a/pkg/__init__.py": []byte("def run():\n    pass\n"),
		"a/pkg/work.py":     []byte("def run():\n    pass\n"),
		"b/pkg/__init__.py": []byte("def run():\n    pass\n"),
		"b/pkg/work.py":     []byte("def run():\n    pass\n"),
	}
	b, err := NewBuilder(context.Background(), BuildOptions{Files: files, Kinds: []Kind{Imports, Calls}, MaxDepth: 10, MaxFiles: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(context.Background(), "main.py"); err != nil {
		t.Fatal(err)
	}
	// The import reaches the call in the loop. After the loop the CFG also
	// has a zero-iteration path, so the import is not definitely bound.
	var paths []string
	for _, call := range b.sourceGraph.Relations() {
		if call.Kind != shared.Calls || call.Location.Path != "main.py" {
			continue
		}
		target, ok := b.sourceGraph.Node(call.Target)
		if !ok || target.Location == nil || target.Name != "run" || call.Location.Line != 7 {
			t.Fatalf("unexpected loop target: %+v", target)
		}
		paths = append(paths, target.Location.Path)
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"a/pkg/work.py", "b/pkg/work.py"}) {
		t.Fatalf("loop candidates: %v, context: %+v", paths, b.resolution)
	}
}
