package analysis

import (
	"context"
	"os/exec"
	"testing"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
)

func graphFixture(t *testing.T, files map[string]string, opts cg.Options) *GraphSnapshot {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	snap := CapturedSnapshot{Report: SnapshotReport{Checkout: root, Snapshot: "fixture"}, Contents: git.Snapshot{Files: map[string][]byte{}}}
	for name, body := range files {
		snap.Contents.Files[name] = []byte(body)
	}
	scope, err := snap.GraphScope(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := scope.Graph(context.Background(), len(files), opts)
	if err != nil {
		t.Fatal(err)
	}
	return graph
}

// +case:id=component_graph,expect=The repository root can also be a component. Nested roots never inherit each other's edges.
func TestComponentDependencyEvidence(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"go.mod":            "module example.org/app\ngo 1.23\nrequire example.org/lib v1.0.0\n",
		"Makefile":          "build: lib/input.txt\n",
		"lib/input.txt":     "data",
		"lib/go.mod":        "module example.org/lib\ngo 1.23\n",
		"lib/unused/go.mod": "module example.org/unused\ngo 1.23\n",
		"lib/main.ts":       "export function target(){return 1}",
		"client/start.ts":   "import {target} from '../lib/main'; export function run(){ return target() }",
		"client/other.ts":   "import {run} from './start'; export function other(){return run()}",
	}, cg.Options{})
	if len(graph.Components) != 3 || len(graph.ComponentDependencies) != 3 || len(graph.Graph.DocumentDependencies()) < 2 || len(graph.Graph.DirectoryDependencies()) != 1 {
		t.Fatalf("roots %v dependencies %+v files %v dirs %v gaps %v", graph.Components, graph.ComponentDependencies, graph.Graph.DocumentDependencies(), graph.Graph.DirectoryDependencies(), graph.Diagnostics)
	}
	for i, kind := range []string{"build", "manifest", "source"} {
		edge := graph.ComponentDependencies[i]
		if edge.Kind != kind || edge.Source != "." || edge.Target != "lib" || len(edge.Evidence) != 1 {
			t.Fatalf("edge %+v", edge)
		}
		if kind == "source" && len(edge.Evidence[0].SourceRelationIDs) == 0 {
			t.Fatal("lost original relations")
		}
	}
}

func TestWorkspaceDependenciesAndUnownedFiles(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"client/package.json":   `{"name":"client","dependencies":{"api":"workspace:*","external":"1.0.0"}}`,
		"service/package.json":  `{"name":"api"}`,
		"external/package.json": `{"name":"external"}`,
		"unowned.ts":            "export const x=1",
	}, cg.Options{})
	if graph.Owner("unowned.ts") != nil || len(graph.ComponentDependencies) != 1 || graph.ComponentDependencies[0].Target != "service" {
		t.Fatalf("deps: %+v, gaps: %v", graph.ComponentDependencies, graph.Diagnostics)
	}
}

// +case:id=component_query_budget,expect=Native graph projections stay complete even with a one-row query limit.
func TestProjectionBudget(t *testing.T) {
	graph := graphFixture(t, map[string]string{
		"a.ts": "import {b} from './b'; export function a(){return b()}",
		"b.ts": "import {c} from './c'; export function b(){return c()}",
		"c.ts": "export function c(){return 1}",
	}, cg.Options{MaxResultRows: 1})
	if len(graph.Graph.DocumentDependencies()) != 2 || len(graph.Graph.SymbolIDs()) < 3 {
		t.Fatalf("incomplete projection: %v, %v", graph.Graph.DocumentDependencies(), graph.Graph.SymbolIDs())
	}
}

// +case:id=package_entry_projection,expect=`A named import through a barrel preserves the symbol, file and directory dependencies independently of component ownership`
func TestPackageEntryProjections(t *testing.T) {
	for _, tt := range []struct{ name, root string }{
		{"self reference", ""},
		{"separate package", "libs/core/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				"package.json":           `{"name":"app"}`,
				"client/use.ts":          "import {work} from '@example/core'; export function run(){return work()}",
				tt.root + "api/index.ts": "export {work} from '../impl/work';",
				tt.root + "impl/work.ts": "export function work(){return 42}",
			}
			files[tt.root+"package.json"] = `{"name":"@example/core","exports":{".":"./api/index.js"}}`
			graph := graphFixture(t, files, cg.Options{})
			nodes := map[string]cg.Node{}
			for _, node := range graph.Graph.Nodes() {
				nodes[node.ID] = node
			}
			var called bool
			for _, edge := range graph.Graph.Relations() {
				if edge.Kind == cg.Calls && nodes[edge.Source].Name == "run" && nodes[edge.Target].Name == "work" {
					target := nodes[edge.Target]
					called = target.Location != nil && target.Location.Path == tt.root+"impl/work.ts"
				}
			}
			if !called {
				t.Fatalf("missing call through re-export: %v", graph.Diagnostics)
			}
			assertDependency := func(edges []cg.Relation, from, to string) {
				t.Helper()
				for _, edge := range edges {
					if nodes[edge.Source].Path == from && nodes[edge.Target].Path == to {
						return
					}
				}
				t.Fatalf("missing dependency %s -> %s: %+v", from, to, edges)
			}
			assertDependency(graph.Graph.DocumentDependencies(), "client/use.ts", tt.root+"impl/work.ts")
			assertDependency(graph.Graph.DirectoryDependencies(), "client", tt.root+"impl")
			if tt.root == "" {
				if len(graph.ComponentDependencies) != 0 {
					t.Fatalf("directory leaked into component graph: %+v", graph.ComponentDependencies)
				}
			} else if len(graph.ComponentDependencies) != 1 || graph.ComponentDependencies[0].Kind != "source" || graph.ComponentDependencies[0].Source != "." || graph.ComponentDependencies[0].Target != "libs/core" {
				t.Fatalf("missing component projection: %+v", graph.ComponentDependencies)
			}
		})
	}
}

// +case=An initializer contributes a cross-file dependency even though its temporary local is omitted in O1.
// +link=repo://docs/view.md
func TestViewerLocalInitializer(t *testing.T) {
	files := map[string]string{
		"lib/impl.ts": "export function work() {return 42}",
		"app/use.ts":  "import {work} from '../lib/impl'; export function run(){const local=work();return local}",
	}
	for _, level := range []cganalysis.Level{cganalysis.O0, cganalysis.O1, cganalysis.O2} {
		g := graphFixture(t, files, cg.Options{Level: level})
		if g.Analysis.Level != level || g.Analysis.Candidates != 2 || g.Documents != 2 {
			t.Fatalf("%s coverage: %+v", level, g.Analysis)
		}
		if level == cganalysis.O0 {
			if len(g.Graph.DocumentDependencies()) > 0 || len(g.Graph.DirectoryDependencies()) > 0 {
				t.Fatal("declarations should not infer dependencies")
			}
			continue
		}
		if len(g.Graph.DocumentDependencies()) != 1 || len(g.Graph.DirectoryDependencies()) != 1 {
			t.Fatalf("%s dependencies: %v", level, g.Graph.DocumentDependencies())
		}
		names := map[string]string{}
		for _, node := range g.Graph.Nodes() {
			names[node.ID] = node.Name
			if level == cganalysis.O1 && node.Name == "local" {
				t.Fatal("ordinary local published as an independent symbol")
			}
		}
		found := false
		for _, edge := range g.Graph.Relations() {
			if edge.Kind == cg.Calls && names[edge.Target] == "work" && (level == cganalysis.O2 || names[edge.Source] == "run") {
				found = true
			}
		}
		if !found {
			t.Fatalf("lost initializer call at %s", level)
		}
	}
}
